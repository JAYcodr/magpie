# Codex quality guard

Baseline 4c654dd8bdb692d871389499928b6fce2a650e8c, brief updated to a1d4a2e2792dee5842eec643fe9615b6e8c87911 before edits.

## Trace

From [accounts_list.go](../../internal/gateway/accounts_list.go), accountsList → modelsListed → listAccounts reads AccountIDs and AccountServes. The pin may even reach an off key through pinOff. Never use it as authorisation. [localid.go](../../internal/provider/localid.go) maps the listed id to OwnModelID. In [gateway.go](../../internal/gateway/gateway.go), handle → serve resolves the model, plans members and pins, then queues the candidate and calls attempt. [fallback.go](../../internal/gateway/fallback.go) expands perKey, planGroup and pinTo. Provider.AccountID identifies the actual candidate. passthrough and translate feed forward → forwardOnce → Provider.Do. Both forward and serve can retry. Inspect HTTP status before either gets control back, and events before passthrough or relayEvents. failTo / streamError reports a stream failure. Native codexUpstreamOn in codex_backend.go also calls client.Do directly. It is a separate path. Requests an agent sends directly to a vendor never enter this process.

TestQualityInventoryToWire follows a listed pin to the second synthetic key on a loopback HTTP server. The fake checks Authorization. A refusal must make exactly one call even with a healthy first key.
