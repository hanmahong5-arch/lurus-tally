package intake

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	domain "github.com/hanmahong5-arch/lurus-tally/internal/domain/intake"
)

const coverWarning = "发票已登记，还有 113.00 元没有对上未开票单据"

type confirmCase struct {
	hold    domain.TaxHold
	docTax  string
	typed   string
	dir     string
	hit     *Hit
	saveErr error
}

func confirmIn(t *testing.T, c confirmCase) (*AcceptResult, *mem, *reg) {
	t.Helper()
	if c.dir == "" {
		c.dir = domain.DirectionIn
	}
	repo := newMem()
	repo.hold = c.hold
	repo.invoice = c.hit
	repo.saveErr = c.saveErr
	invoices := &reg{}
	id := uuid.New()
	doc := &domain.Document{
		ID: id, TenantID: uuid.New(), Source: domain.SourceFile,
		Direction: domain.DirectionIn, Status: domain.StatusNeedsReview, SellerTaxNo: c.docTax,
	}
	repo.docs[id] = doc
	svc := &Service{Repo: repo, Invoices: invoices}
	res, err := svc.Accept(context.Background(), AcceptInput{
		TenantID: doc.TenantID, Actor: uuid.New(), ID: id, Direction: c.dir,
		InvoiceNo: "24317000000012345678", InvoiceType: "数电普票", PartnerID: uuid.New(),
		IssueDate: time.Date(2026, 3, 15, 0, 0, 0, 0, time.UTC),
		Excl:      decimal.RequireFromString("100"), Tax: decimal.RequireFromString("13"),
		Total: decimal.RequireFromString("113"), SellerTax: c.typed,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res == nil || res.Document == nil || res.Document.Status != domain.StatusAccepted || res.Document.InvoiceID == nil {
		t.Fatalf("%+v", res)
	}
	return res, repo, invoices
}

func TestAccept_ClashStillReturnsDocument(t *testing.T) {
	t.Run("different tax", func(t *testing.T) {
		res, repo, invoices := confirmIn(t, confirmCase{
			hold: domain.TaxHold{Found: true, Supplier: true, Existing: "91110000BBB"}, docTax: "9131 0000aaa",
		})
		if invoices.n != 1 || repo.saved != "" || res.TaxCode != "tax_different" {
			t.Fatalf("n=%d saved=%q code=%q", invoices.n, repo.saved, res.TaxCode)
		}
		if res.Warning != "这家供应商已有另一个税号，没有改。发票已登记，还有 113.00 元没有对上未开票单据" {
			t.Fatalf("warning %q", res.Warning)
		}
	})
	t.Run("tax taken", func(t *testing.T) {
		res, repo, invoices := confirmIn(t, confirmCase{
			hold: domain.TaxHold{Found: true, Supplier: true, TakenByOther: true}, docTax: "9131 0000aaa",
		})
		if invoices.n != 1 || repo.saved != "" || res.TaxCode != "tax_taken" {
			t.Fatalf("n=%d saved=%q code=%q", invoices.n, repo.saved, res.TaxCode)
		}
		if res.Warning != "这个税号已记在别的往来单位上，没有改。发票已登记，还有 113.00 元没有对上未开票单据" {
			t.Fatalf("warning %q", res.Warning)
		}
	})
	t.Run("already registered", func(t *testing.T) {
		existing := uuid.New()
		res, repo, invoices := confirmIn(t, confirmCase{
			hold: domain.TaxHold{Found: true, Supplier: true, Existing: "91110000BBB"}, docTax: "9131 0000aaa",
			hit: &Hit{InvoiceID: existing, Status: "issued"},
		})
		if invoices.n != 0 || repo.saved != "" || res.TaxCode != "tax_different" || *res.Document.InvoiceID != existing {
			t.Fatalf("n=%d saved=%q code=%q id=%s", invoices.n, repo.saved, res.TaxCode, res.Document.InvoiceID)
		}
		if res.Warning != "这家供应商已有另一个税号，没有改。这张发票已经登记过，收件已核对" {
			t.Fatalf("warning %q", res.Warning)
		}
	})
}

func TestAccept_EmptySupplierTaxSaved(t *testing.T) {
	want := "已记下税号，下次同一税号会选出这家供应商。发票已登记，还有 113.00 元没有对上未开票单据"
	t.Run("typed", func(t *testing.T) {
		res, repo, invoices := confirmIn(t, confirmCase{hold: domain.TaxHold{Found: true, Supplier: true}, typed: "9131 0000aaa"})
		if invoices.n != 1 || repo.saved != "91310000AAA" || res.TaxCode != "saved" || res.Warning != want {
			t.Fatalf("n=%d saved=%q code=%q warning=%q", invoices.n, repo.saved, res.TaxCode, res.Warning)
		}
	})
	t.Run("fallback", func(t *testing.T) {
		res, repo, _ := confirmIn(t, confirmCase{hold: domain.TaxHold{Found: true, Supplier: true}, docTax: "9131 0000aaa"})
		if repo.saved != "91310000AAA" || res.TaxCode != "saved" || res.Warning != want {
			t.Fatalf("saved=%q code=%q warning=%q", repo.saved, res.TaxCode, res.Warning)
		}
	})
	t.Run("not canonical yet", func(t *testing.T) {
		res, repo, _ := confirmIn(t, confirmCase{
			hold: domain.TaxHold{Found: true, Supplier: true, Existing: "9131 0000aaa"}, typed: "91310000AAA",
		})
		if repo.saved != "91310000AAA" || res.TaxCode != "saved" || res.Warning != want {
			t.Fatalf("saved=%q code=%q warning=%q", repo.saved, res.TaxCode, res.Warning)
		}
	})
}

func TestAccept_SameTaxStoresNothing(t *testing.T) {
	res, repo, invoices := confirmIn(t, confirmCase{
		hold: domain.TaxHold{Found: true, Supplier: true, Existing: "91310000AAA"}, typed: "91310000aaa",
	})
	if invoices.n != 1 || repo.saved != "" || res.TaxCode != "" || res.Warning != coverWarning {
		t.Fatalf("n=%d saved=%q code=%q warning=%q", invoices.n, repo.saved, res.TaxCode, res.Warning)
	}
}

func TestAccept_ReceiptMatchSavesEmptyTax(t *testing.T) {
	repo := newMem()
	repo.hold = domain.TaxHold{Found: true, Supplier: true}
	id := uuid.New()
	doc := &domain.Document{
		ID: id, TenantID: uuid.New(), Source: domain.SourceReceipt,
		Direction: domain.DirectionIn, Status: domain.StatusNeedsReview, SellerTaxNo: "9131 0000aaa",
	}
	repo.docs[id] = doc
	invoices := &reg{}
	match := uuid.New()
	res, err := (&Service{Repo: repo, Invoices: invoices}).Accept(context.Background(), AcceptInput{
		TenantID: doc.TenantID, Actor: uuid.New(), ID: id, Direction: domain.DirectionIn,
		PartnerID: uuid.New(), MatchBillID: &match,
	})
	if err != nil || invoices.n != 0 || res.Document.Status != domain.StatusAccepted || repo.saved != "91310000AAA" || res.TaxCode != "saved" {
		t.Fatalf("err=%v n=%d saved=%q code=%q res=%+v", err, invoices.n, repo.saved, res.TaxCode, res)
	}
	if res.Warning != "已记下税号，下次同一税号会选出这家供应商。已核对，未自动收款" {
		t.Fatalf("warning %q", res.Warning)
	}
}

func TestAccept_IgnoredTaxCodesLeaveTheInvoice(t *testing.T) {
	cases := []struct {
		name string
		hold domain.TaxHold
		tax  string
		dir  string
		err  error
	}{
		{name: "missing", hold: domain.TaxHold{Found: true, Supplier: true}},
		{name: "not supplier", hold: domain.TaxHold{Found: true}, tax: "9131 0000aaa"},
		{name: "outgoing", hold: domain.TaxHold{Found: true, Supplier: true}, tax: "9131 0000aaa", dir: domain.DirectionOut},
		{name: "store", hold: domain.TaxHold{Found: true, Supplier: true}, tax: "9131 0000aaa", err: errors.New("db")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, repo, invoices := confirmIn(t, confirmCase{hold: tc.hold, docTax: tc.tax, dir: tc.dir, saveErr: tc.err})
			if invoices.n != 1 || repo.saved != "" || res.TaxCode != "" || res.Warning != coverWarning {
				t.Fatalf("n=%d saved=%q code=%q warning=%q", invoices.n, repo.saved, res.TaxCode, res.Warning)
			}
		})
	}
}
