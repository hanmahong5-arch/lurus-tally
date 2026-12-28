# Tally 记忆检索 / Memory search

先发布支持 POST /api/v1/memories/search 和 as_of 的 Memorus，再验证代理为 POST 绑定租户并关闭正文日志。保留 MEMORUS_BASE_URL 的 /api/v1 后缀。单个试点设置 MEMORUS_JSON_SEARCH=true 后重启。默认 false 保留旧 GET，查询词可能出现在 URL 日志中。若禁止记录查询词，出现异常时清空 MEMORUS_API_KEY 并重启以关闭记忆，不要回切 GET。

The opt-in POST mode sends the query, user, equality filters and historical instant in the body. No redirect or automatic GET fallback is allowed. Every hit must match the requested user, record ID and filters. An invalid batch fails as unavailable. Only an explicit empty results array is a successful miss. This switch covers search only. Object reads and writes need separate validation.

在 Tally 根目录执行以下检查。未指定二进制时真实服务用例会跳过。通过后仍需验证线上代理、真实账户权限和负载预算。

```sh
TALLY_TEST_MEMORUS_SERVER=/absolute/path/to/memorus-server go test -count=1 -v ./internal/pkg/memorusclient -run TestScoped
```

The live test launches three loopback processes in sequence against one temporary SQLite store. It writes a synthetic customer preference, kills and restarts the server, verifies scoped recall, other-shop and other-customer misses, pre-write history and rejected credentials, then deletes and checks absence before and after another restart. It does not measure backup erasure or answer quality.
