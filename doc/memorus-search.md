# Tally 记忆检索 / Memory search

先发布支持 POST /api/v1/memories/search 和 as_of 的 Memorus，再验证代理为 POST 绑定租户并关闭正文日志。保留 MEMORUS_BASE_URL 的 /api/v1 后缀。单个试点设置 MEMORUS_JSON_SEARCH=true 后重启。默认 false 保留旧 GET，查询词可能出现在 URL 日志中。若禁止记录查询词，出现异常时清空 MEMORUS_API_KEY 并重启以关闭记忆，不要回切 GET。

The opt-in POST mode sends the query, user, equality filters and historical instant in the body. No redirect or automatic GET fallback is allowed. Every hit must match the requested user, record ID and filters. An invalid batch fails as unavailable. Only an explicit empty results array without a partial recall warning is a successful miss. This switch covers search only. Object reads and writes need separate validation.

代理须保留 `X-Memorus-Recall` 响应头。GET 和 POST 即使返回 200，只要包含 `partial` 标记，Tally 就丢弃整批记录，包括空结果。此时不能判定客户没有付款偏好，也不能用部分结果自动做业务决策。索引恢复后再由用户查询。

For GET and POST, preserve the `X-Memorus-Recall: partial` response header through proxies. The client returns no rows and `ErrPartialRecall`, which also matches `ErrUnavailable`. It does not automatically retry. A missing header on older servers cannot establish index readiness.

在 Tally 根目录执行以下检查。未指定二进制时真实服务用例会跳过。通过后仍需验证线上代理、真实账户权限和负载预算。

```sh
TALLY_TEST_MEMORUS_SERVER=/absolute/path/to/memorus-server go test -count=1 -v ./internal/pkg/memorusclient -run TestScoped
```

The live test launches three loopback processes in sequence against one temporary SQLite store. It writes a synthetic customer preference, kills and restarts the server, verifies scoped recall, other-shop and other-customer misses, pre-write history and rejected credentials, then deletes and checks absence before and after another restart. It does not measure backup erasure or answer quality.


## 按事件键追加 / Idempotent log append

仅在服务端已支持 `mode=log_once` 且代理保留 `Idempotency-Key` 后调用
`AddLogOnce(ctx, userID, content, meta, key)`。业务端首次提交前需为事件生成并持久保存
小写标准 UUIDv4 和原始载荷。人工核对后若需再次提交，必须保留原租户、用户、来源、
正文、元数据和事件键。不要改用新键、普通日志或其他协议。停用此接口前先核对未决事件。
不要在日志中记录事件键、回执 ID 或请求正文。

和 `AddLog` 共用并发限制、严格的 201 回执校验和禁止自动重试的传输。收到合法的
409 错误且没有 `stored_id` 时，`errors.Is(err, ErrWriteConflict)` 表示永久冲突。
如有有效回执，使用 `var pending *HistoryPending` 和 `errors.As(err, &pending)` 取得
`pending.StoredID` 供原授权范围内核对历史。此时也匹配 `ErrWriteUnknown`。
无法验证的 409 同样按未决处理。以上错误都支持 `IsUnavailable`。

Deploy a server supporting `log_once` and verify proxy header forwarding before opting in.
Persist a canonical UUIDv4 and the original event before the first call. Use the same
identity, payload and key for any explicitly reconciled resubmission. The client shares
the write limiter and does not retry, redirect or fall back. A valid 409 without a stored
ID maps to permanent `ErrWriteConflict`. A valid stored ID maps to `*HistoryPending`
and `ErrWriteUnknown`. Reconcile only within the original scope and keep identifiers
out of logs. Ordinary `Add` and `AddLog` do not send this header.

## 日志导入与写入并发 / Log imports and write pacing

多个导入任务应共享同一客户端。用 `Config.WriteConcurrency` 限制 `Add` 和 `AddLog` 的合计在途数，默认 0 不设限。客户端排队时间用调用方的 context 控制。租户内所有产品、密钥和实例的并发仍要合计规划。这里只新增 Go 接口，未修改线上配置。

追加独立事件用 `AddLog`，保存返回的 `Memory.ID`。重复提交同一内容会产生两条记录。原有 `Add` 继续返回本地回显，不提供 ID。HTTP 429 通过 `WriteRejected` 返回等待时间，先降并发再考虑有限重试。超时断连、部分提交和不可信回执会返回 `ErrWriteUnknown`，请按原账户与事件核对后再决定是否补写。两种错误均支持 `IsUnavailable`，写入不会自动重试或跟随重定向。

Use one long-lived client per credential. Set `Config.WriteConcurrency` to a
positive number (1?65535) to share a limit across `Add`, `AddLog` and `AddLogOnce` requests
on that client. Zero keeps the previous unbounded behavior. This is a Go
client setting. No production configuration is changed. Set a caller
deadline to bound queue time. HTTP timeout starts after admission. Reads
and deletes use their existing transport. A separate write breaker shares
the HTTP connection pool and does not count 429s as upstream outages.

Use `AddLog(ctx, userID, content, meta)` only for append-only events. It
requires HTTP 201 and a canonical UUID in the root `id` field. Check the
returned `Memory.ID` against the original account after restart. Repeating
the same content creates a second row. Legacy `Add` keeps its local echo
and empty ID. Neither method follows redirects or retries the write.

Use `errors.As` with `var rejected *memorusclient.WriteRejected` for HTTP
429. Reduce aggregate concurrency across clients sharing a tenant. Respect
`rejected.RetryAfter` before a bounded retry. Zero also means that no usable
delay was available. When `errors.Is(err, memorusclient.ErrWriteUnknown)`
is true, reconcile the original account and event before retrying. Both
errors satisfy `IsUnavailable`. No automatic replay occurs. Run
`TestAddLogLive` using the server binary setup above.

## 付款方式复核 / Payment handoff

先在 Memorus 配置按密钥绑定来源和租户的独立发送方、接收方。使用单值路由 payment_method，主体类型 partner，唯一属性 payment_method，启用 handoff，仅授权指定接收方及其当前版本号。配置示例见 [真实客户端测试](../internal/pkg/memorusclient/handoff_live_test.go)。撤回时移除接收方或递增版本号，所有实例生效后复测。不要复用旧版本号。撤回交接不会撤回普通读取权限。

In a Tally instance with AI routes enabled, configure MEMORUS_BASE_URL ending in /api/v1 and MEMORUS_API_KEY for the authenticated recipient. Enable MEMORUS_HANDOFF=true and restart only the pilot. Default off. Roll back by disabling the flag and restarting. This is independent of MEMORUS_JSON_SEARCH. Suppress request/response bodies and subject paths in proxy logs.

### 免复制领取 / Single-use inbox

先部署支持 /inbox 的单实例 Memorus，绑定租户及 forge、tally 两个独立来源。
保留下文的核验开关，后端再设置 MEMORUS_INBOX=true，前端构建再设置
NEXT_PUBLIC_MEMORUS_INBOX=true。两者默认关闭。最后启用 Forge 发送。
店主打开客户详情，确认姓名后选择「核验交接」→「领取并核验 Forge 交接」。
打开页面不会自动领取，手动输入交接码时禁用领取。发送后两分钟内有效。
若断网或切换窗口，原交接可能已消耗，请与发送方核对再重新发送。

POST /api/v1/ai/customer-memory/claim accepts only customer_id. The server fixes
issuer forge, route payment_method, and uses the authenticated shop and active
customer. The response follows the verification contract. Never retry a claim
or cache a result. Stop the sender first on rollback. Disable the inbox switches
and rebuild the UI. Manual verification stays independent.

For the browser replay below, enable both public handoff flags and correction,
set TALLY_TEST_FORGE_ROOT, TALLY_TEST_INBOX=1 and TALLY_TEST_CORRECT=1.
Use --profile inbox-correction. The first claim must match the receipt, the
second must clear proof. The manual path runs separately in the same browser.

### 店主操作 / Owner workflow

先验证上述后端权限，再在 web 构建时设置 NEXT_PUBLIC_MEMORUS_REVIEW=true 和 NEXT_PUBLIC_MEMORUS_HANDOFF=true。默认关闭。店主打开客户详情，选择「核验交接」，确认客户后粘贴 Forge 发来的 64 位交接码，点「核验付款方式」。只显示本次核实的值和证据编号，不修改订单。切换客户、离开窗口或满一分钟会隐藏内容。需要复核原文时返回查询，选择付款方式并比对证据编号。若编号变化、失效、无权或断网，先暂停使用，向发送方重新确认。不要把交接码放入链接、日志或工单。

Build with both public flags above after enabling the server route. Only owners see the control. A match is a point-in-time check. Recheck before use. The page does not subscribe to remote revocations. Disable the backend flag immediately for rollback, then rebuild without the handoff flag. No automatic order changes or model calls.

To replay with the browser instructions below, also build with NEXT_PUBLIC_MEMORUS_CORRECT=true. Before running Go tests, set TALLY_TEST_FORGE_ROOT to the Forge checkout with Python dependencies installed and TALLY_TEST_CORRECT=1. Set TALLY_TEST_CHROMIUM if using a local executable. Run production and recovery separately. Use --profile handoff-correction in the Memorus tally_review.py summarizer (handoff if correction is disabled). The code is issued by the Forge adapter and injected into the test process. Clipboard transport and the Forge sender UI remain outside this test.

POST /api/v1/ai/customer-memory/verify accepts only customer_id (canonical UUID) and revision (64 lowercase hex characters) as JSON, up to 1024 bytes. The authenticated shop determines user_id. The subject is partner:<customer_id>. The caller needs ai.use and cost.view plus the existing AI entitlement. The trusted sender supplies a revision issued for this recipient. No model, search or cached answer participates.

| HTTP | 客户端处理 / Client behavior |
| --- | --- |
| 200 supported | 仅本次展示 value 和一条 evidence_ids 引用。再次使用前复核。Display as text and reverify before reuse. |
| 200 stale | 清除旧值，重新取得授权证据。Clear the prior value. Do not infer whether the customer exists. |
| 400 / 401 / 403 | 检查输入、登录或权限，禁止显示历史值。Check input or access. |
| 503 | 暂不可核实，允许手工确认。Check configuration and service health before retrying. |

This lookup is advisory. It never records a payment or changes the ledger. No receipt delivery UI is included. Ordinary chat recall follows a separate path.

```sh
TALLY_TEST_MEMORUS_SERVER=/absolute/path/to/memorus-server go test -count=1 -v ./internal/pkg/memorusclient ./internal/adapter/handler/ai -run 'Test(PaymentHandoff|HandoffLive|ScopedLive)'
```

真实服务用例复用临时 SQLite。门店身份由测试注入，客户查询使用 SQL 模拟，尚需在预发布环境验证真实登录、权限、数据库和代理。未设置二进制路径时跳过真实服务用例。


## 普通聊天和历史查询 / Scoped customer recall

先升级 Memorus。验证 GET /api/v1/objects/{subject_id}?user_id={shop}&include_untyped=false 响应包含完全相同的 user_id、subject_id 和所请求的 as_of 时刻，且 truncated 为 false。禁止代理共享缓存或记录含客户、门店的完整 URL。随后发布 Tally。门店来自登录上下文。此保护始终开启，独立于 MEMORUS_HANDOFF 和 MEMORUS_JSON_SEARCH。

当前和历史的结构化事实只取自通过复核的对象。单值属性发生重叠、冲突标记存在或与客户属性定义不符时，只提示确认，不把冲突值交给模型。未能唯一识别客户时，不带入标记了客户的备注。搜索结果缺失门店归属时整批丢弃。旧服务未返回门店标识时，结构化事实暂不可用，已验证的普通备注仍可使用。回退请关闭记忆并重启，不要恢复旧版无门店过滤的对象读取。

Deleting only a correction can reopen its predecessor. To forget the attribute, remove every version in scope and verify current and historical absence. This fixture checks online recall only. It does not attest to erasure from backups. Free-text notes without a slot and prior chat messages can independently mention the same value.

The live test uses the same customer UUID and service key in two shops. Both GET and POST search modes must pass current prompts, correction, historical tool output, deletion of a correction and removal of both typed rows. Run with a freshly built server. A skipped test provides no live evidence.

```sh
TALLY_TEST_MEMORUS_SERVER=/absolute/path/to/memorus-server go test -count=1 -v ./internal/pkg/memorusclient ./internal/app/ai -run 'Test(ScopedObject|ScopedCustomerRecallLive|RecallNoRawTypedFallback|RecallAsOfConflicts|LegacySearchRequiresShop)'
```


## 店主遗忘单项属性 / Owner-requested attribute erasure

先部署支持 all_versions 的 Memorus，并启用历史与回执。验证后在试点 Tally 配置 MEMORUS_FORGET=true 并重启。默认关闭。只允许有登录身份的店主操作当前门店的有效客户。使用现有 AI 路由、权益和操作权限检查，不向模型注册删除工具。禁用时关闭开关并重启，已删除数据不会还原。

POST /api/v1/ai/customer-memory/forget 只接受以下四个字段。expected_shop_id 必须与当前登录门店一致，旧版三字段请求返回 400。attribute 必须在 [Tally 客户属性表](../internal/app/ai/customer_ontology.go) 内。调用前向店主展示当前门店、客户、属性和全部版本范围，多值属性将删除该属性下的所有条目。切换门店或客户时清空待确认操作。

```json
{"customer_id":"11111111-1111-4111-8111-111111111111","attribute":"payment_method","confirm":"all_versions","expected_shop_id":"22222222-2222-4222-8222-222222222222"}
```

### 手机端操作 / Mobile owner controls

先升级 Tally 后端，再在构建时同时开启 NEXT_PUBLIC_MEMORUS_REVIEW 和 NEXT_PUBLIC_MEMORUS_FORGET。
后端还需开启 MEMORUS_REVIEW 与 MEMORUS_FORGET。先用合成门店试点。停用时先关后端，再关前端重建。
店主打开客户页，选择属性并查询。点“删除此属性的记忆”，核对[确认页](customer-forget-mobile.png)的门店、
客户和属性，勾选后才能删除全部在线版本。包括确认前新增的记录。当前值为空时也可能有历史版本。
取消、切换客户或属性、离开窗口或原查询一分钟到期后必须重新查询。提交后若中断，
离开页面不能撤销已发出的请求。请先核对审计与在线状态，禁止直接重发。

Deploy the stricter backend first. A shop change invalidates the confirmation. The browser
does not follow redirects or retry. Do not send an Idempotency-Key. A repeated deletion
could affect new records. Enable the browser smoke with TALLY_TEST_FORGET=1, or use lost
to withhold a committed response. Leave unset for the external erasure test. The browser
covers single-value attributes and requires a fresh query. Earlier backups, free text,
other attributes and business records are outside this operation.

| Response | What the caller should do |
| --- | --- |
| 200 online_checked | Invalidate local views. Show erased count and receipt digest if present. A zero count means no matching rows. If audit_recorded is false, reconcile the activity log without resending the deletion. |
| 400 / 401 / 403 / 404 | Check confirmation, owner identity and active customer. No Memorus write was requested. |
| 503 | Check feature configuration, active customer lookup and audit writer. The handler requires the intent record before dispatch. |
| 502 unconfirmed, timeout or lost connection | Keep the result unknown. Reconcile server receipts, current and historical views before any new request. Disable automatic retries at clients and proxies. |

The scope is one typed attribute, including all agents and multi-value entries. No billing records, free-text notes, earlier conversations or independent copies are removed. No automatic remote-device or snapshot erasure is implied. A receipt digest is a reference, not a replay file. Preserve the source erasure log for restoration. Deleting one correction through the older row operation may re-open a prior value.

```sh
TALLY_TEST_MEMORUS_SERVER=/absolute/path/to/memorus-server go test -count=1 -v ./internal/pkg/memorusclient ./internal/adapter/handler/ai -run TestForget
```

本机测试走真实 Memorus，店主身份、活动日志与客户查询由测试替身提供。生产试点前验证真实身份、数据库事务、权益、代理重试策略和回执留存。当前交付为 API，没有新增前端按钮。


## 店主核对单项记忆 / Owner evidence review

先确认 Memorus 支持 GET /api/v1/objects/{subject_id}/slots/{slot}，再在启用 AI、已配置记忆服务的 Tally 后端设置 MEMORUS_REVIEW=true。前端构建时设置 NEXT_PUBLIC_MEMORUS_REVIEW=true。两项均默认关闭。可先停后端并重启，再移除前端入口。本功能不需要启用删除，也不会把证据交给模型。

打开客户详情，选择付款方式、结账方式、送货地址、送货时间、配送方式、包装要求、对接人、发票要求或价格约定，再按“查询”。有依据时显示值和编号。冲突或证据不足时请先向客户确认。多值偏好、自由备注和历史聊天不在范围内。已显示内容是查询时的快照，切换属性、客户、会话或窗口时清除，前台一分钟后自动隐藏。其他设备的撤权或删除不会实时推送，请重新查询。请勿将付款方式当作实际支付凭证。

POST /api/v1/ai/customer-memory/evidence

```json
{"customer_id":"11111111-1111-4111-8111-111111111111","attribute":"payment_method","expected_shop_id":"22222222-2222-4222-8222-222222222222"}
```

The authenticated shop determines the scope. expected_shop_id only checks for a stale view. A named shop owner must pass the standard AI entitlement and permission gates. The new endpoint rechecks membership and active customer before and after the upstream call. Linked shops require an existing account mapping and a live platform owner role. Unlinked shops use the local mapping. No role cache or last-known fallback is used for the additional checks. Reads do not provision accounts. The evidence and verification POSTs bypass idempotency replay. Do not cache or log bodies at intervening proxies.

Only supported returns value and evidence_id. Missing, ended, not_yet, multiple, conflict, incomplete and unstructured carry no proof or value. Never treat 401, 403, 404, 503 or a transport failure as missing. Recheck the current shop, customer and account before trying again. A lookup and a concurrent erasure are not atomic.


### 手机端复测 / Mobile regression

[查看 390 × 844 合成客户截图](customer-review-mobile.png)。点“关闭”返回列表，无需键盘。切换客户后应重新选择属性，删除所有版本后再查应显示“暂无相关记录”。

From web/ run `bun install --frozen-lockfile` and install Playwright Chromium or set TALLY_TEST_CHROMIUM to its executable. Stop concurrent Next builds in this checkout. From the repository root in PowerShell run the following with an absolute path to a compatible Memorus server.

```powershell
$env:TALLY_TEST_MEMORUS_SERVER = 'C:\path\to\memorus-server.exe'
$env:TALLY_TEST_REVIEW_BROWSER = '1'
go test -v -count=1 ./internal/adapter/handler/ai -run '^TestCustomerReviewBrowser$'
```

Require PASS for the named test. Missing opt-in or server path skips it. Optionally set TALLY_TEST_SCREENSHOT to a writable PNG path. The test uses local dev sign-in, the real Next proxy, Gin handlers and an ephemeral SQLite service. It checks the evidence ID, no-store, touch dismissal, customer switching, keyboard dismissal and a fresh read after erasing the synthetic slot through the API. Shop membership, customer directory and audit storage are fixtures. Test real SSO, PostgreSQL, live role changes and device behavior separately before enabling a pilot.


### 第 83 轮 · 核对来源 / Source inspection

先部署支持 `GET /api/v1/objects/{subject_id}/slots/{slot}/source` 的 Memorus，再升级 Tally 后端和前端。沿用两项 REVIEW 开关。旧服务不支持时显示暂时无法核实，禁止回退到全文搜索。先用合成客户完成上述浏览器复测，再用真实身份系统验证撤权。回滚时先关闭后端开关。

店主点“查看来源”，界面重新核对门店、客户、属性、证据编号和当前值，展示[记忆原文及生效时间](customer-source-mobile.png)。生效时间以北京时间显示，未明确指定时使用记录创建时间。文字中只有一处匹配且不构成明显的局部数字时才高亮。重复值或写法不同时阅读完整段落。高亮只表示文字匹配，仍需核对单位、否定词和适用对象。

新写入的客户事实只在模型摘录去除首尾空白后能匹配当前用户消息且不超过 500 个字符时保留摘录，标记 `tally_text_kind=turn_excerpt`。其他情况生成带“【整理摘要】”前缀的属性摘要，标记 `summary`。该检查不判断模型提取的值是否正确。历史内容未回填。展示的是保存的记忆文本，可能经过整理，不能当作客户逐字原话、付款凭据或完整聊天记录。其他属性的摘录也可能提及同一信息，单属性删除不会自动涂改这些摘录。

```http
POST /api/v1/ai/customer-memory/source
Content-Type: application/json

{"customer_id":"11111111-1111-4111-8111-111111111111","attribute":"payment_method","expected_shop_id":"22222222-2222-4222-8222-222222222222","expected_evidence_id":"33333333-3333-4333-8333-333333333333"}
```

A matched response contains exactly status, evidence_id, value, content and effective_from. A changed response contains only status. A correction, removal or conflict invalidates the previous receipt. The panel drops stale results on errors or changes and retains the original one-minute expiry across source requests. The check cannot prevent a concurrent removal after the last read. The web test uses a synthetic stored excerpt, verifies a single highlight and checks a deletion between the initial lookup and opening its source.


**测试边界**　Next 开发模式首次按需编译时曾间歇出现页面外框已显示、客户列表未发请求。脚本现在先请求一次页面完成编译，再进行浏览器导航，不自动重试交互。连续 4 次通过只覆盖预编译后的开发路由。上线前需在预发布环境使用实际 SSO 和生产静态资源单独验证首次访问。设置截图路径时，失败截图会保存在同路径追加 `.failure.png` 的文件中。


### 第 169 轮 · 客户详情首查 / First query in the customer drawer

客户详情的内容直接显示在最终位置，背景仍淡入。其他页面的抽屉保留原来的滑动方式。
未提前读客户资料或记忆，也未改变授权、缓存、失效时间和删除确认。需要回退时去掉
客户页 Sheet 上的 stationary 属性并重新构建。

在第 84 轮生产构建步骤中同时开启 NEXT_PUBLIC_MEMORUS_REVIEW、NEXT_PUBLIC_MEMORUS_CORRECT
和 NEXT_PUBLIC_MEMORUS_FORGET。测试时设置 TALLY_TEST_CORRECT=1、TALLY_TEST_FORGET=1、
TALLY_TEST_QUERY_TIMING=1，不设置 TALLY_TEST_FORGE_ROOT。使用 Memorus 的
scripts/bench/tally_review.py 和 --profile query 解析 20 轮串行日志。

The optional query profile measures action start to browser request, request to
response headers and headers to verified visible content. The first interval
includes browser automation waiting for the button to stop moving. The second
includes the proxy and service. Neither isolates database latency. shiftPx is
the absolute horizontal displacement of the lookup button between selection
and click. No timing is collected by the product in normal use.

### 第 84 轮 · 首访和恢复 / First navigation and recovery

先在 web 目录安装固定依赖并执行生产构建。每次生产模式测试均启动独立的本机身份服务、Next 服务器、Chromium、Go 测试后端和 SQLite Memorus。使用合成店主走登录页、OIDC 授权码、PKCE、JWKS 和 Tally JWT 中间件。生产构建中只允许 OIDC 提供方。门店映射、店主角色、客户目录、审计与部分业务接口仍为测试替身。不要将测试身份服务放入部署配置。

```powershell
Set-Location web
bun install --frozen-lockfile
$env:NEXT_PUBLIC_MEMORUS_REVIEW = "true"
bun run build
if ($LASTEXITCODE) { throw "build failed" }
Set-Location ..
$env:TALLY_TEST_REVIEW_BROWSER = "1"
$env:TALLY_TEST_MEMORUS_SERVER = 'C:\path\to\memorus-server.exe'
$env:TALLY_TEST_REVIEW_MODE = "production"
go test -v -count=20 ./internal/adapter/handler/ai -run '^TestCustomerReviewBrowser$' | Tee-Object -FilePath "$env:TEMP/review84-production.log"
if ($LASTEXITCODE) { throw "one or more browser trials failed" }
```

| TALLY_TEST_REVIEW_MODE | 场景 | 观察重点 |
|---|---|---|
| production | 生产构建，首次打开客户页前无预请求 | 登录回调、首次可操作、重新加载、查询及来源复核 |
| recovery | 生产构建，先让收银模式接口返回一次 503，再单独模拟客户端脚本不可用 | 先隐藏客户内容。点重试后恢复。脚本不可用时可以用原生链接刷新 |
| cold | 开发模式，浏览器触发客户路由编译 | 区分编译、页面加载和接口请求。编译缓存可能存在 |
| dev（默认） | 开发模式，先编译客户路由 | 重复验证功能，排除首次路由编译时间 |

先完成 production 和 recovery，再运行开发模式。开发服务器会修改 .next 目录，重新进入生产测试前需重建。收银模式读取超过 8 秒时中止并提示重试。状态未知、响应不完整或失败期间，零售后台页面保持隐藏。该设备的收银模式只用于遮挡界面，访问控制仍由后端执行。

Run one mode at a time. Service workers are disabled in these browser checks. The production test uses compiled Next assets under a local Node server, not the deployed image, external IdP, physical phone or a production database. Each REVIEW_RESULT records elapsed milliseconds from the customer document request to an enabled attribute selector after opening the first customer, then a reload to that same point. Evidence and source intervals include the interaction and UI assertions. The initial login, model calls and server startup are outside these timings. Recovery adds the deliberate retry and must be reported separately.


[服务不可用时重试](customer-review-retry.png) · [脚本未启动时刷新](customer-review-stalled.png)

复测批次使用各自的日志文件。在 Memorus 仓库根目录执行 `python scripts/bench/tally_review.py production 20 <log> <report.json>` 汇总完整串行日志。分别替换模式、次数和路径。失败及跳过保留在总次数中，计时统计只包含完成的操作。每组至少 20 次成功才计算 p95。单一合成客户路径不能代表真实用户成功率。


### 第 85 轮 · 已核实来源的更正 / Confirmed owner correction

[手机端核对页](customer-correction-mobile.png)。查看来源后点“更正记忆”，输入新值，核对客户、属性、原值和新值。确认后仅修改当前记忆，已有订单和历史版本保留。临时草稿随原快照到期或离开窗口清除。若页面提示记录变化或结果未核实，重新查询后再决定。避免重复确认。

1. 先部署支持条件更正的 Memorus，限定同一存储只有一个写入进程。先完成同门店旧值、并发、撤权、重启和删除复测。
2. Tally 需要已启用的 AI、审计、记忆客户端、MEMORUS_REVIEW=true 与 MEMORUS_CORRECT=true。前端构建时设置 NEXT_PUBLIC_MEMORUS_REVIEW=true 和 NEXT_PUBLIC_MEMORUS_CORRECT=true。更正默认关闭，不要求启用删除。回退时关闭后端更正开关并重启，再移除前端开关，已确认的记录继续生效。
3. 在第 84 轮生产构建测试基础上，设置 TALLY_TEST_CORRECT=1，保留 TALLY_TEST_REVIEW_MODE=production。额外检查正常确认、重读来源、提交成功但响应丢失、手动查回以及删除后的缺失状态。只在临时门店运行。后端重启测试为 TestCustomerCorrectionLive。

```http
POST /api/v1/ai/customer-memory/correct
Content-Type: application/json

{"expected_shop_id":"22222222-2222-4222-8222-222222222222","customer_id":"11111111-1111-4111-8111-111111111111","attribute":"payment_method","expected_evidence_id":"33333333-3333-4333-8333-333333333333","expected_value":"月结30天","value":"到店刷卡","confirm":"correct_current"}
```

Only a currently authorized owner can submit an explicit correction for an active buyer. The API checks AI execution and cost access. The backend sets the source to tally-ai. A changed response never includes the replacement value. An applied receipt requires a fresh ID and matching readback. The browser checks again before showing success. A 503 or lost response may follow a committed write. Never retry automatically or replay cached acknowledgements. The application audit records the actor, tenant, target, attribute, request ID and outcome without the old or new text. Membership and storage writes span separate systems. Revocation during a write can suppress the acknowledgement even if the write completed. Inspect the latest authorized state before deciding what to do.


### 更正后检查模型输入 / Prompt replay

设置 `TALLY_TEST_MEMORUS_SERVER` 指向本机构建的 Memorus 服务程序，运行以下命令。确认输出明确显示 PASS，未配置程序时可能跳过。

```sh
go test -v -count=5 ./internal/adapter/handler/ai -run '^TestCustomerCorrectionLive$'
```

使用临时数据库。把月结30天更正为月结60天并重启，向客户上下文提出不含答案的问题。旧值必须消失，新值只出现一次。删除两个版本后再次重启，模型输入必须与原问题完全相同。默认搜索可以返回旧引文，接入方应使用当前属性视图并过滤重复的结构化命中。

This test exercises the real prompt builder after correction and erasure across restarts. It checks the context supplied to a model. It does not call a model or measure answer accuracy.

### Forge 联调 / Forge contract

The Memorus repository's `scripts/eval/forge_tally.py` builds the Go test
binary and runs `TestForgePaymentHandoffLive` against a disposable loopback
server. The test supplies a shop and role in the Gin context and simulates
an active customer. It exercises the Tally HTTP handler, permission check,
orchestrator and real Memorus client. It does not run login, billing checks,
the production customer database or the browser. A clerk must get 403 before
customer lookup. The owner must receive only the current proof or stale.

联调使用临时身份和合成偏好，禁止使用生产密钥。先配置独立接收方，再显式启用
Tally 复核，最后开放 Forge 签发。任何更正、撤权或删除后，使用前重新复核。

### PostgreSQL 待发送队列 / Transactional log outbox

仅用于用户明确同意、可撤回的店铺日志。迁移 000061 创建队列表，不启用自动投递。
现有对话摘要仍走 `AsyncWriteMemory` 与 `Add`，客户事实仍用结构化接口。
不要双写，不要把原始账单、支付凭证、密钥或整段对话放入队列。

1. 先升级所有 Memorus 实例并确认代理保留事件键，部署 000061。应用角色应受 RLS
   约束，具备表的 SELECT、INSERT、UPDATE 权限。使用服务端已授权的店铺 UUID。
2. 在业务事务设置 `SELECT set_config('app.tenant_id', $1, true)`，传入店铺 UUID
   字符串。为每个事件生成随机 UUIDv4，在同一事务记录业务来源、版本、同意范围和键，
   调用 `client.EnqueueLog(ctx, tx, shop, key, text, meta)`。错误时回滚。
   `ErrOutboxBusy` 可能是重复、并发竞争或容量不足，先查原事件，禁止换键。
3. 事务提交后，通过独立连接调用 `client.PendingLogs(ctx, db, shop, 100)`。
   投递前按键重新核实来源、撤权状态、服务目标及存储连续性。先用单个工作协程，
   逐条调用 `client.DeliverLog(ctx, db, shop, key)`。超时、断联、提交结果不明时，
   用 `client.LogOutcome(ctx, db, shop, key)` 查本地状态。只有仍授权的 pending
   可按原键有限重试。调用方负责退避和重试上限。429 等待时间持久化成功后才生效。
4. 用户撤回时在业务事务调用 `client.CancelLog(ctx, tx, shop, key)`。
   已发出的请求可能已在服务端生效，须另行核对并执行远端删除。停止发送后再切换
   密钥、地址或恢复旧快照。回滚迁移前须核对、归档并清空队列表。

| State | Handling |
| --- | --- |
| pending | Recheck authorization and original storage before retry. A remote commit may already exist. |
| stored | Keep the historical receipt. Verify the current record separately before reuse. |
| history | Reconcile the remote history with the receipt ID. Do not append a replacement. |
| conflict, rejected | Stop, inspect the source and configuration. Do not issue a fresh key. |
| cancelled | No further dispatch. Check for a previous remote commit before confirming deletion. |

Each shop can hold 1,024 pending events of at most 16 KiB each including serialized
metadata. PostgreSQL holds the approved payload in clear until terminal state.
Protect the database, WAL and backups. Terminal rows free the queue slot and
clear the payload, retaining event IDs, destination digest, timestamps, state
and any receipt ID. Budget separately for cumulative terminal rows. Never log
payloads, keys or receipts. The destination digest includes the exact base URL
and service credential. Rotations hide pending events from the new client.
Reconcile under the original binding before changing either. The application
must independently enforce current shop authorization and consent.

Use a dedicated delivery connection after the business commit. A row lock spans
one HTTP attempt with a 10-second overall context limit and the client timeout.
A process exit releases the lock when PostgreSQL detects the lost connection.
A concurrent dispatch skips locked rows. Missing, unavailable, locked and
deferred rows can return `ErrOutboxMissing` without revealing another tenant.
No automatic worker or retry loop is installed. Avoid bulk fan-out.

Run `go test ./internal/pkg/memorusclient -run Outbox` for client transitions.
For PostgreSQL, set `TALLY_OUTBOX_EMPTY_TEST_DSN` to a fresh disposable local
database, then run `go test -tags integration -count=1 -v ./internal/pkg/memorusclient -run '^TestOutboxPostgres$'`.
The test creates schema tally and leaves synthetic rows. Dispose of the isolated
database afterward. An unset DSN skips the test.

### 店铺队列健康度 / Shop outbox health

部署 000061 后在写入低峰运行迁移 000062。它添加终态索引，建索引期间可能阻塞写入。
仅由已获店铺权限的运营进程调用。店铺 UUID 必须来自已核验的业务上下文。
查询设置事务内租户，使用 RLS 角色，最长等待两秒。失败时报告未知，不能显示为零积压。

```go
health, err := client.OutboxHealth(ctx, db, shop)
if err != nil {
    return err
}
sample, err := json.Marshal(health.MetricsSnapshot())
```

- `used` 是本店所有投递目标共享的占用槽数，上限 `limit` 为 1024。满额时暂停接收新任务，
  不可丢弃旧事件。当前地址和凭证下的到期与延期数量分别为 `ready` 和 `deferred`。
  `other` 表示不属于当前绑定的已占用槽。核对密钥轮换与原投递流程，不要跨绑定重发。
- `observed_at` 为数据库采样时间的 Unix 秒。当前绑定最老待发时长
  `oldest_pending_seconds` 包含延期事件。没有当前待发项或存在未来入队时间时返回 -1。
  若有积压且时长未知，应检查时钟。就绪不保证空闲，投递中的记录可能持有锁。
- `held` 包含历史待核对、冲突与拒绝。`completed` 合计已存储和已取消，不能当作成功次数。
  两者都不占槽。趋势上升时检查归档和数据盘余量，禁止直接清表或据此推算剩余磁盘天数。
  任何终态分组超过采样上限时 `terminal_capped` 为真，计数只能作下界。

Apply migration 000062 before polling. Stop polling before rolling back this index.
Use a verified shop context and an application role subject to RLS. The schema 1
snapshot has no content, keys or identifiers. Keep it inside the authorized
shop boundary. Observe the database timestamp and report stale or failed
samples as unknown. No event is claimed, sent or removed. The 1,024 pending
slots are shared across this shop's destinations. Age and state breakdowns
cover this binding only. Check old bindings when other slots remain occupied.
Each of held, stored and cancelled is capped independently at 4,096. An extra
row probe sets the overflow flag. The common completed count combines stored
and cancelled. Use the separate Go fields for reconciliation. These counts
track retained records, not physical bytes, completed writes per second or
delivery success. Never infer free disk space from queue capacity.

## R222 聊天召回与操作超时 / Chat recall and deadlines

先升级 Tally 服务端，再升级 Web。Memorus 需支持返回带 id、created_at、event 的 201 事实回执。
旧聊天客户端可忽略新增字段，旧服务未提供状态时新版页面不推测结果。现有店主功能开关保持不变。
回滚前端前先清理试点设备的聊天缓存，旧版无法读取新范围格式。

`POST /api/v1/ai/chat` 的 SSE `done` 可以带 `recall_status`。状态只描述本轮生成回答前的检索。

| 值 | 解读 | UI guidance |
|---|---|---|
| used | 已向模型提供相关记忆，无法证明它采纳了内容 | Notes supplied to the model |
| empty | 未找到可用匹配，不能断言从未记录 | No usable match for this query |
| partial | 索引、客户对象或补充检索不完整，需另行核实 | Verify important details independently |
| timeout | 初次检索超时 | Retry the read later |
| unavailable | 暂时无法检索 | Service or response unavailable |
| disabled | 本轮未自动检索，不披露原因 | Automatic recall skipped |

聊天页和抽屉按账号、门店、角色隔离。只在权限检查成功后恢复同范围的最近 50 条本地消息。
没有归属的旧缓存不再加载。切换身份后中断旧流，收到拒绝时两个入口同时隐藏正文并清理缓存。
状态提示不会保存或加入下一轮提示。未通知客户端的远程撤权、已有历史回答中的旧事实和设备上的其他副本仍需单独处理。

店主查询、查看来源、更正、删除、核验和领取交接均采用 10 秒客户端等待上限。
原有一分钟展示期限独立生效。超时或收到不明确回执后，应重新查询当前记录，核对审计记录或联系发送方。
客户端取消等待不能撤销已经执行的写入。禁止据此推断删除失败并自动重发。

Deploy the API before the web bundle. Old SSE clients may ignore the new field. A missing field has no inferred status.
The local transcript uses a single slot scoped to account, shop and role. Clear it before rolling back to an older UI.
A successful entitlement probe is required for restore. This display guard cannot enforce remote erasure or replace server authorization.
The customer fact tool now requests a receipt even for facts without dates. An invalid or missing receipt leaves the outcome
unconfirmed. Check the current record before another write. A valid receipt confirms acknowledgement only.
The 10-second UI timer is a client deadline. Successful read latency and the one-minute display expiry are measured separately.

Browser replay with TALLY_TEST_REVIEW_TIMEOUT=1 holds one refresh until the [timeout notice](memory-timeout-222.png),
checks manual retry and verifies a [partial recall notice](memory-chat-222.png) through the SSE handler and proxy.
The test injects a fixed model reply and recall status. Reload restores the authorized conversation without a live indicator.

## R223 跨标签页与身份切换 / Cross-tab consistency

店主提交更正或删除时，这家门店在本浏览器保存的 AI 对话会被清空。聊天正文缺少逐条事实的引用信息，
本轮无法准确挑出受影响的句子。页面在[确认前提示清空范围](memory-reset-223.png)。发出请求前和请求结束后都更换门店版本，
其中包括回执丢失或写入被拒绝的情况。请先核对当前记录，避免重复操作。仅打开确认页不会清空。

同源的其他标签页监听版本变化，聊天页和抽屉会中止旧流、移除过时的上下文；旧版本缓存即使被恢复也不再加载。
版本只用于判断缓存新旧，不证明服务端写入成功。浏览器禁止共享存储时只能在当前文档内通知。
不覆盖同店以外的历史、其他浏览器、其他设备、离线导出、后台工具写入或服务端直接变更。

Deploy this Web client and its Next proxy together. Reload old tabs after upgrading.
Chat, the pending-plan probe and customer-memory requests carry X-Tally-Expected-Scope.
The proxy compares the rendered user, shop and normalized role with its session before forwarding.
The header is a consistency check only. Never use it as a credential or log its contents.
A mismatch returns 403 with no-store. Backend authorization still applies. A pending request already sent to Go
cannot be recalled by a client-side cancellation. Plan confirmation, cancellation and revert are unchanged.
For rollback deploy the previous UI and proxy together and clear the previous history slot before reuse.

To replay, enable the R222 deadline settings, TALLY_TEST_REVIEW_TABS=1, TALLY_TEST_CORRECT=1 and
TALLY_TEST_FORGET=1 or lost. Use the tabs or tabs-lost profile in Memorus tally_review.py.
The second page uses the same browser context. It verifies that a correction and an erasure clear both
the visible transcript and local history, then checks that the next request has an empty history after reload.
The test also sends three read-only requests with mismatched identity fields. It uses a local test issuer.
