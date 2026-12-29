// Package ai — memory integration helpers for the AI Drawer.
//
// These functions implement the recall+write pattern:
//   - Before sending to LLM: search memorus for relevant past context
//   - After LLM responds: asynchronously write a summary back to memorus
//
// Chat continues when memory fails. The terminal event reports recall
// separately from the asynchronous write path.
package ai

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/memorusclient"
)

// ObjectReader requires a verified shop filter, including for historical reads.
type ObjectReader interface {
	GetScopedObject(ctx context.Context, userID, subjectID string, asOf *time.Time) (*memorusclient.ObjectView, error)
}

// scopedFacts is the sole source of typed customer facts for both chat paths.
func scopedFacts(mc MemoryClient, ctx context.Context, shop, subject string, at *time.Time) ([]memorusclient.Memory, map[string]bool) {
	reader, ok := mc.(ObjectReader)
	if !ok || strings.TrimSpace(shop) == "" {
		return nil, nil
	}
	v, err := reader.GetScopedObject(ctx, shop, subject, at)
	if err != nil {
		if !errors.Is(err, memorusclient.ErrUnsupported) {
			countMemoryOp(memOpRecall, err)
		}
		return nil, nil
	}
	if v == nil || v.Truncated || v.SubjectID != subject || v.UserID != shop || (at == nil) != (v.AsOf == nil) || (at != nil && !at.Equal(*v.AsOf)) {
		return nil, nil
	}
	// Prevent a second, unlabelled search copy from bypassing a conflict or cap.
	ids := map[string]bool{}
	for _, slot := range v.Slots {
		for _, f := range slot.Values {
			ids[f.ID] = true
		}
		if slot.Current != nil {
			ids[slot.Current.ID] = true
		}
	}
	for _, c := range v.Conflicts {
		for _, id := range c.IDs {
			ids[id] = true
		}
	}
	return typedMemories(v, subject), ids
}

// A typed search hit may be obsolete or disputed even when highly ranked.
// Only untyped notes can supplement the authoritative object view.
func searchNotes(rows []memorusclient.Memory, shop, subject string, typed map[string]bool) []memorusclient.Memory {
	notes := make([]memorusclient.Memory, 0, len(rows))
	for _, m := range rows {
		if typed[m.ID] || (m.UserID != "" && m.UserID != shop) {
			continue
		}
		if id, ok := m.Metadata["user_id"]; ok && id != shop {
			continue
		}
		inner, _ := m.Metadata["metadata"].(map[string]any)
		if id, ok := inner["tally_tenant_id"]; ok && id != shop {
			continue
		}
		if _, ok := inner[MemorySlotKey]; ok {
			continue
		}
		if _, ok := m.Metadata[MemorySlotKey]; ok {
			continue
		}
		if subject != "" && memorySubject(m) != subject {
			continue
		}
		notes = append(notes, m)
	}
	return notes
}

// multiValuesPerSlot bounds how many rows of one multi-valued slot (allergy,
// taste, regular_items, other, …) typedMemories emits. The object view lists
// a slot's values newest-first (memorus sorts each slot's rows by effective
// time descending before building the view), so capping here keeps the
// latest ones. Without a cap, a customer with many notes on one slot could
// fill the whole customerMemoryLimit and push out the single-valued current
// facts and the conflict warning below — the ones a question about the
// customer needs most.
const multiValuesPerSlot = 3

// typedMemories turns a customer's object view into recall lines, ordered by
// what a question about the customer needs most: conflicts first (the model
// must ask, never guess), then every single-valued slot's current value, then
// each multi-valued slot's newest values (capped at multiValuesPerSlot).
// customerMemories later truncates this list at customerMemoryLimit, so the
// order here is what survives a customer with many notes.
func typedMemories(view *memorusclient.ObjectView, subject string) []memorusclient.Memory {
	if view == nil {
		return nil
	}
	tag := func(slot string) map[string]any {
		return map[string]any{"metadata": map[string]any{MemorySubjectKey: subject, MemorySlotKey: slot}}
	}
	var conflicts, singles, multis []memorusclient.Memory
	blocked := map[string]bool{}
	warn := func(slot string) {
		if blocked[slot] {
			return
		}
		blocked[slot] = true
		conflicts = append(conflicts, memorusclient.Memory{ID: "conflict:" + slot, Content: "记录不一致，请向店主确认，不要自行选一个。", Metadata: tag(slot)})
	}
	for _, c := range view.Conflicts {
		warn(c.Slot)
	}
	for _, s := range view.Slots {
		// Do not let inconsistent writer metadata turn a single payment
		// method into multiple simultaneously valid choices.
		if slot, known := customerSlot(s.Slot); known && slot.Single != s.Single {
			warn(s.Slot)
		}
		if s.Single && (len(s.Values) != 1 || s.Current == nil || len(s.Current.ConflictWith) > 0 || (len(s.Values) == 1 && s.Values[0].ID != s.Current.ID)) {
			warn(s.Slot)
		}
		for _, row := range s.Values {
			if len(row.ConflictWith) > 0 {
				warn(s.Slot)
			}
		}
	}
	for _, s := range view.Slots {
		if blocked[s.Slot] {
			continue
		}
		if s.Single {
			if s.Current != nil {
				singles = append(singles, memorusclient.Memory{ID: s.Current.ID, Content: s.Current.Content, Metadata: tag(s.Slot)})
			}
			continue
		}
		values := s.Values
		if len(values) > multiValuesPerSlot {
			values = values[:multiValuesPerSlot]
		}
		for _, v := range values {
			multis = append(multis, memorusclient.Memory{ID: v.ID, Content: v.Content, Metadata: tag(s.Slot)})
		}
	}
	out := make([]memorusclient.Memory, 0, len(conflicts)+len(singles)+len(multis))
	out = append(out, conflicts...)
	out = append(out, singles...)
	out = append(out, multis...)
	return out
}

// asyncMemoryWriteTimeout bounds a fire-and-forget memory write. It is detached
// from the request context (which ends when the HTTP response is sent) but must
// still be bounded so a hung memorus connection cannot pin the goroutine and its
// connection indefinitely.
const asyncMemoryWriteTimeout = 5 * time.Second

// MemoryClient is the interface the orchestrator uses for memory operations.
// memorusclient.Client satisfies this interface; tests supply a mock.
type MemoryClient interface {
	Search(ctx context.Context, userID, query string, limit int) ([]memorusclient.Memory, error)
	Add(ctx context.Context, userID, content string, meta map[string]any) (*memorusclient.Memory, error)
}

const memorySearchLimit = 5

// AugmentMessagesWithMemory formats retrieved memories into a context prefix
// that is prepended to the user message before sending to the LLM.
//
// The returned string is the user message possibly prefixed with a
// "--- 历史记忆 ---" block containing relevant past context.
func AugmentMessagesWithMemory(memories []memorusclient.Memory, userMessage string) string {
	if len(memories) == 0 {
		return userMessage
	}
	var b strings.Builder
	b.WriteString("--- 历史记忆（店主此前告诉你的备注）---\n")
	for _, m := range memories {
		b.WriteString("• ")
		b.WriteString(m.Content)
		b.WriteByte('\n')
	}
	b.WriteString("---\n")
	b.WriteString(userMessage)
	return b.String()
}

// AugmentMessagesWithMemoryOrFallback searches memorus for memories relevant
// to userMessage and returns the augmented message. On any error (including
// ErrUnavailable) it returns the original userMessage unchanged.
func AugmentMessagesWithMemoryOrFallback(mc MemoryClient, ctx context.Context, userID, userMessage string) string {
	return AugmentWithCustomerMemory(mc, ctx, userID, userMessage, nil)
}

// FilteredSearcher is implemented by memory clients that can restrict a search
// to memories whose metadata matches (memorusclient.Client does).
type FilteredSearcher interface {
	SearchWithFilter(ctx context.Context, userID, query string, limit int, metaEq map[string]string) ([]memorusclient.Memory, error)
}

// customerMemoryLimit bounds the recall of one customer's own memories: a
// question about a customer ("接待张三要注意什么") wants all of them, and they
// rarely share words with the question.
const customerMemoryLimit = 10

// customerMemoryFetch is how many of the customer's own memories are asked
// for: every changed value leaves its old row behind as history, which is
// dropped here, so asking for only customerMemoryLimit let a long history
// (a payment method changed a dozen times) push the current facts out.
const customerMemoryFetch = 30

// AugmentWithCustomerMemory is AugmentMessagesWithMemoryOrFallback for a
// message about customer (nil = not about exactly one customer).
//
// With a customer, the customer's own memories are fetched by filter as well
// as by similarity, and every memory about a DIFFERENT customer is dropped —
// "张三喜欢少糖" must never reach a prompt about 李四. The customer's own
// memories skip the relative score floor (they are on topic by construction);
// superseded values are still dropped.
func AugmentWithCustomerMemory(mc MemoryClient, ctx context.Context, userID, userMessage string, customer *CustomerRef) string {
	out, _, _ := recallMemories(mc, ctx, userID, userMessage, customer)
	return out
}

// RecallStatus describes the initial chat context only. Used means that
// context reached the prompt. Empty means no usable match in a completed
// lookup. Neither is evidence of a write or of the model citing a source.
type RecallStatus string

const (
	RecallUsed        RecallStatus = "used"
	RecallEmpty       RecallStatus = "empty"
	RecallPartial     RecallStatus = "partial"
	RecallUnavailable RecallStatus = "unavailable"
	RecallTimeout     RecallStatus = "timeout"
	RecallDisabled    RecallStatus = "disabled"
)

func recallMemories(mc MemoryClient, ctx context.Context, userID, userMessage string, customer *CustomerRef) (string, int, RecallStatus) {
	if mc == nil || strings.TrimSpace(userID) == "" {
		return userMessage, 0, RecallDisabled
	}
	// Memories are kept per shop and may hold purchase prices the owner said
	// earlier; a caller without cost.view gets no recall at all.
	if costHidden(ctx) {
		return userMessage, 0, RecallDisabled
	}
	memories, err := mc.Search(ctx, userID, userMessage, memorySearchLimit)
	countMemoryOp(memOpRecall, err)
	if err != nil {
		switch {
		case errors.Is(err, memorusclient.ErrPartialRecall):
			return userMessage, 0, RecallPartial
		case errors.Is(err, context.DeadlineExceeded), errors.Is(ctx.Err(), context.DeadlineExceeded):
			return userMessage, 0, RecallTimeout
		default:
			return userMessage, 0, RecallUnavailable
		}
	}
	status := RecallUsed
	if customer != nil {
		subject := CustomerSubject(customer.ID)
		own, typed := scopedFacts(mc, ctx, userID, subject, nil)
		memories = searchNotes(memories, userID, "", typed)
		fs, ok := mc.(FilteredSearcher)
		// An empty, verified object returns a non-nil set of zero IDs.
		// A missing or rejected object cannot support a negative claim.
		if typed == nil || !ok {
			status = RecallPartial
		}
		if ok {
			var rows []memorusclient.Memory
			rows, err = fs.SearchWithFilter(ctx, userID, userMessage, customerMemoryFetch,
				map[string]string{MemorySubjectKey: subject})
			countMemoryOp(memOpRecall, err)
			if err == nil {
				own = append(own, searchNotes(rows, userID, subject, typed)...)
			} else {
				status = RecallPartial
			}
		}
		memories = customerMemories(own, memories, subject, customer.Name)
	} else {
		var general []memorusclient.Memory
		for _, m := range searchNotes(memories, userID, "", nil) {
			if memorySubject(m) == "" {
				general = append(general, m)
			}
		}
		memories = relevantMemories(general)
	}
	if len(memories) == 0 {
		if status != RecallPartial {
			status = RecallEmpty
		}
		return userMessage, 0, status
	}
	return AugmentMessagesWithMemory(memories, userMessage), len(memories), status
}

// customerMemories merges the customer's own memories (first) with the
// similarity hits, drops hits about other customers, and applies the usual
// relevance rules to the untagged remainder.
func customerMemories(own, similar []memorusclient.Memory, subject, name string) []memorusclient.Memory {
	seen := make(map[string]bool, len(own)+len(similar))
	var mine, untagged []memorusclient.Memory
	for _, m := range append(append([]memorusclient.Memory{}, own...), similar...) {
		if seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		switch memorySubject(m) {
		case subject:
			mine = append(mine, m)
		case "":
			untagged = append(untagged, m)
		}
	}
	out := relevantMemories(untagged)
	kept := 0
	for _, m := range mine {
		if strings.TrimSpace(m.Content) == "" || isSuperseded(m) {
			continue
		}
		if kept == customerMemoryLimit {
			break
		}
		kept++
		if name != "" {
			// "老李说…" is about 李四; say so, or the model doubts it applies.
			label := name
			if slot, ok := customerSlot(memoryMetaString(m, MemorySlotKey)); ok {
				label += "·" + slot.Label
			}
			m.Content = "（客户 " + label + "）" + m.Content
		}
		out = append(out, m)
	}
	// The customer's own facts go first.
	sort.SliceStable(out, func(i, j int) bool {
		return memorySubject(out[i]) == subject && memorySubject(out[j]) != subject
	})
	return out
}

// memorySubject returns the subject_id a hit was written with, "" if none.
// memorus returns the stored payload as a hit's metadata; the caller's own
// metadata sits under its "metadata" key.
func memorySubject(m memorusclient.Memory) string {
	return memoryMetaString(m, MemorySubjectKey)
}

// memoryMetaString returns a string the caller wrote into a hit's metadata.
func memoryMetaString(m memorusclient.Memory, key string) string {
	inner, _ := m.Metadata["metadata"].(map[string]any)
	s, _ := inner[key].(string)
	return s
}

func isSuperseded(m memorusclient.Memory) bool {
	s, ok := m.Metadata["superseded_by"].(string)
	return ok && s != ""
}

// memoryRelativeFloor drops hits scoring below this fraction of the best hit.
// memorus always returns its top-k, relevant or not; unfiltered, 16 of the 20
// lines a replayed scenario injected into the prompt were unrelated to the
// question. 0.5 was fixed before measuring, not tuned on the scenario.
const memoryRelativeFloor = 0.5

// relevantMemories keeps what is worth putting in front of the LLM: not an
// older value that a later statement replaced (memorus marks it
// `superseded_by` and keeps it only as history), not an empty hit, and not a
// hit far below the best one.
func relevantMemories(ms []memorusclient.Memory) []memorusclient.Memory {
	var top float64
	for _, m := range ms {
		if m.Score > top {
			top = m.Score
		}
	}
	out := make([]memorusclient.Memory, 0, len(ms))
	for _, m := range ms {
		if strings.TrimSpace(m.Content) == "" {
			continue
		}
		if isSuperseded(m) {
			continue
		}
		if top > 0 && m.Score < memoryRelativeFloor*top {
			continue
		}
		out = append(out, m)
	}
	return out
}

// memoryTextMaxRunes bounds one remembered statement. Counted in runes: the
// old byte cut split Chinese characters and wrote invalid UTF-8.
const memoryTextMaxRunes = 500

// BuildMemorySummary returns what to remember from one chat turn: the user's
// own words, which is where the business facts live ("张三要求送货前一天电话
// 确认", "矿泉水进价调整为每箱 35 元"). memorus deduplicates repeats and lets a
// changed value supersede the old one, so the text is stored as said.
//
// Returns "" (nothing to remember) for a pure question — it states no fact.
// The tenant goes into the write's metadata, not into the text: in the text it
// polluted matching and was echoed into every prompt.
func BuildMemorySummary(_ uuid.UUID, userMsg, _ string) string {
	text := strings.TrimSpace(userMsg)
	if text == "" || isPureQuestion(text) {
		return ""
	}
	if r := []rune(text); len(r) > memoryTextMaxRunes {
		text = string(r[:memoryTextMaxRunes])
	}
	return text
}

func isPureQuestion(text string) bool {
	if strings.HasSuffix(text, "？") || strings.HasSuffix(text, "?") || hasAny(text, questionWords) {
		return true
	}
	asks := hasAny(text, requestWords) || startsAClause(text, clauseRequestWords)
	// "以后给他打九五折" is a standing arrangement, not a one-off ask.
	return asks && !hasAny(text, standingWords)
}

// startsAClause reports whether a clause of text (split at Chinese/ASCII
// punctuation) begins with one of words.
func startsAClause(text string, words []string) bool {
	clauses := strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune("，,。.；;！!、 ", r) })
	for _, c := range clauses {
		for _, w := range words {
			if strings.HasPrefix(c, w) {
				return true
			}
		}
	}
	return false
}

func hasAny(text string, words []string) bool {
	for _, w := range words {
		if strings.Contains(text, w) {
			return true
		}
	}
	return false
}

// A message is a question or a one-off request — not a fact to remember —
// when it asks something (typed without "？" as often as with it) or asks the
// assistant to do something now. Stored anyway, "赵六来了，给他推荐点零食"
// came back as a note and the assistant said "他之前提到是买零食的".
var (
	questionWords = []string{"吗", "什么", "多少", "怎么", "哪", "是否", "有没有", "能不能", "可不可以", "为啥", "为什么"}
	requestWords  = []string{"帮我", "帮忙", "给我", "查一下", "查查", "查下", "看一下", "看看", "列一下", "算一下", "统计一下"}
	// Imperative only at the start of a clause: "给他推荐点零食" asks, while
	// "周姐说她女儿下周来帮她取货" narrates.
	clauseRequestWords = []string{"帮他", "帮她", "给他", "给她"}
	standingWords      = []string{"以后", "每次", "都要", "一律", "总是", "记一下", "记住", "下次"}
)

// MemorySubjectKey is the memorus metadata key naming who a memory is about.
// memorus only compares (dedups / supersedes) memories with the same subject.
const MemorySubjectKey = "subject_id"

// CustomerSubject is the subject_id of memories about one customer.
func CustomerSubject(partnerID uuid.UUID) string {
	return "partner:" + partnerID.String()
}

// MemoryWriteMeta is the metadata attached to a turn written back to memorus.
// customer is the one customer the turn is about, or nil.
func MemoryWriteMeta(tenantID uuid.UUID, customer *CustomerRef) map[string]any {
	meta := map[string]any{"source": "tally-ai", "tally_tenant_id": tenantID.String()}
	if customer != nil {
		meta[MemorySubjectKey] = CustomerSubject(customer.ID)
	}
	return meta
}

// A memory filed under a customer because of an address form (老李 → 李四,
// the only customer surnamed 李) rather than the full name carries
// attribution=alias and the form itself, so a wrong guess can be found and
// moved later.
const (
	MemoryAttributionKey = "attribution"
	MemoryAliasKey       = "alias"
	AttributionAlias     = "alias"
)

// TurnWriteMeta is the metadata of a chat turn written back to memorus:
// MemoryWriteMeta plus the alias mark when the customer came from one.
func TurnWriteMeta(tenantID uuid.UUID, about Attribution) map[string]any {
	return markAliasAttribution(MemoryWriteMeta(tenantID, about.Customer), about.Alias)
}

// markAliasAttribution records in meta that the customer was inferred from
// alias; a no-op for "" (named in full).
func markAliasAttribution(meta map[string]any, alias string) map[string]any {
	if alias != "" {
		meta[MemoryAttributionKey] = AttributionAlias
		meta[MemoryAliasKey] = alias
	}
	return meta
}

// Attribution is the one customer a message is about (nil: none, or not
// exactly one) and, when the message only used an address form, that form.
type Attribution struct {
	Customer *CustomerRef
	Alias    string
}

// CustomerResolver finds the customers whose names appear in a message.
type CustomerResolver interface {
	MatchCustomersInText(ctx context.Context, tenantID uuid.UUID, text string) ([]CustomerRef, error)
}

// ResolveCustomer returns the one customer text is about, or nil when it
// names none, several, or a name that several customers share. A name that
// only occurs inside a longer matched name does not count: "张三丰要发票"
// is about 张三丰, not also 张三. Errors resolve to nil — the memory is then
// written untagged and recalled unfiltered, as before.
//
// It runs inside the request (the RLS-scoped connection lives there), not in
// the fire-and-forget write goroutine.
func ResolveCustomer(ctx context.Context, cr CustomerResolver, tenantID uuid.UUID, text string) *CustomerRef {
	return AttributeCustomer(ctx, cr, tenantID, text).Customer
}

// AttributeCustomer is ResolveCustomer that also says whether the customer
// was found by an address form.
func AttributeCustomer(ctx context.Context, cr CustomerResolver, tenantID uuid.UUID, text string) Attribution {
	if cr == nil || strings.TrimSpace(text) == "" {
		return Attribution{}
	}
	cands, err := cr.MatchCustomersInText(ctx, tenantID, text)
	if err != nil {
		return Attribution{}
	}
	byName := make(map[string][]CustomerRef)
	for _, c := range cands {
		byName[c.Name] = append(byName[c.Name], c)
	}
	names := make([]string, 0, len(byName))
	for n := range byName {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool { return len([]rune(names[i])) > len([]rune(names[j])) })
	rest := text
	var named []string
	for _, n := range names {
		if strings.Contains(rest, n) {
			named = append(named, n)
			rest = strings.ReplaceAll(rest, n, "\x00")
		}
	}
	if len(named) == 0 {
		// Named only by an address form (老李 / 王老板)?
		if sm, ok := cr.(SurnameMatcher); ok {
			c, form := resolveAliasInText(ctx, sm, tenantID, text)
			return Attribution{Customer: c, Alias: form}
		}
		return Attribution{}
	}
	if len(named) != 1 || len(byName[named[0]]) != 1 {
		return Attribution{}
	}
	c := byName[named[0]][0]
	return Attribution{Customer: &c}
}

// AsyncWriteMemory fires a goroutine to write a memory summary to memorus.
// It is a no-op when mc is nil or there is nothing to remember, and reports
// whether a write was started. A failure (or a panic, recovered so memorus can
// never crash the server) is counted and logged, never returned.
func AsyncWriteMemory(mc MemoryClient, userID string, summary string, meta map[string]any) bool {
	if mc == nil || summary == "" {
		return false
	}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				countMemoryOp(memOpWrite, panicError(r))
			}
		}()
		// Detach from the request lifecycle (which ends when the HTTP response is
		// sent) but bound the write so a hung memorus cannot leak the goroutine.
		ctx, cancel := context.WithTimeout(context.Background(), asyncMemoryWriteTimeout)
		defer cancel()
		_, err := mc.Add(ctx, userID, summary, meta)
		countMemoryOp(memOpWrite, err)
	}()
	return true
}
