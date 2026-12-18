# Codex quality guard

Baseline 4c654dd8bdb692d871389499928b6fce2a650e8c, brief updated to a1d4a2e2792dee5842eec643fe9615b6e8c87911 before edits.

## Trace

From [accounts_list.go](../../internal/gateway/accounts_list.go), accountsList → modelsListed → listAccounts reads AccountIDs and AccountServes. The pin may even reach an off key through pinOff. Never use it as authorisation. [localid.go](../../internal/provider/localid.go) maps the listed id to OwnModelID. In [gateway.go](../../internal/gateway/gateway.go), handle → serve resolves the model, plans members and pins, then queues the candidate and calls attempt. [fallback.go](../../internal/gateway/fallback.go) expands perKey, planGroup and pinTo. Provider.AccountID identifies the actual candidate. passthrough and translate feed forward → forwardOnce → Provider.Do. Both forward and serve can retry. Inspect HTTP status before either gets control back, and events before passthrough or relayEvents. failTo / streamError reports a stream failure. Native codexUpstreamOn in codex_backend.go also calls client.Do directly. It is a separate path. Requests an agent sends directly to a vendor never enter this process.

TestQualityInventoryToWire follows a listed pin to the second synthetic key on a loopback HTTP server. The fake checks Authorization. A refusal must make exactly one call even with a healthy first key.

## Terminal errors

An opted-in Server uses qualityGuard.selectOne before the candidate loop and qualityPermit.send after signing in forwardOnce. A permit is internal context state for one send. qualityStream buffers a single SSE event before exposing it. HTTP 529 and structured 529 errors revoke all permits of the source and persist its hash via steady.WriteFile. Earlier output and tools cannot be recalled. Failures of storage latch the entire guard closed. The app event list survives restart and qualityNotify asks macOS or Linux for a desktop notification without depending on a signed Wails host. No normal Server enables this by default.

## Local scoring

[QualityHandler](../../internal/gateway/quality_panel.go) serves a loopback-only profile of the same gateway. It restricts entry to HTTP Responses, Chat and model listing. Its admin actions require the random startup secret and same origin. Only this listener is protected. Inventory changes, a minute tick and request-time checks call reconcile. A job in [quality_probe.go](../../internal/gateway/quality_probe.go) pins a single plan member and calls forwardOnce with a fresh SDK body. No body, credential or answer is passed to a scoring site. JSON and complete SSE text feed strict Analyze. A successful recheck still needs a separate restore. See [detector.go](../../internal/fingerprint/detector.go) for coverage, the pinned hashes and the decision rule.

## Interrupted work

Before a signed send the permit creates a private marker. A write failure leaves that marker for recoverUnfinished, which quarantines an uncertain source at restart. A missing or unreadable state file after initialization closes the guard. The stop generation and side file are watched by [run-protected.py](../../cmd/magpie-guard/run-protected.py) for a foreground task in a detached worktree on macOS. See the [Chinese runbook and limits](../codex-quality-delivery.zh-CN.md).

## Evidence

[quality_history.go](../../internal/gateway/quality_history.go) stores a separate SQLite timeline beside the state file. The admin export accepts Source (eight characters), Batch and a UTC Since inclusive / Until exclusive interval. A permit records one gateway dispatch at most. A second authorization increments blocked replays. A mapped 529 alone never trips the breaker. Unknown external retries remain null. TestQualityAuditReplay and TestQualityAuditUnavailable cover missing history on the old path and independence of quarantine from audit writes.

## Periodic checks

[quality_period.go](../../internal/gateway/quality_period.go) checks eligibility under the guard mutex at selection, before dispatch and in the count. Expiry is persistent. A minute tick wakes the existing serial worker. It claims only one due source and persists three reservations before a periodic batch starts. Dispatch converts a reservation into a timestamp. Unused reservations are removed at completion or conservatively charged on startup. Explicit and inventory probes are counted separately. TestQualityDeadline covers missing and expired timestamps. TestQualityPeriodicBudget exercises insufficient capacity and second-question isolation.

## Comparable passes

[quality_compare.go](../../internal/gateway/quality_compare.go) keeps the last qualified observation separate from the active record. A previous batch is linked only if source, model, workspace, endpoint version, proxy digest and scoring policy match. The digest key lives in quality.json.local and is excluded from exports. Older profiles do not establish a baseline until the first successful new observation. TestQualityComparison supplies summary scores only. The phase-two results and rollback steps are in [the test report](../quality-evidence/phase2/results.md).
