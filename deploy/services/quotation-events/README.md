# Quotation callbacks on the phone service

Install the Linux build of ./cmd/quotation-events at ~/golive-telephony/bin/quotation-events-linux-amd64. Install the adjacent unit under ~/.config/systemd/user, run systemctl --user daemon-reload and enable it with systemctl --user enable --now golive-quotation-events. Check GET http://127.0.0.1:18994/readyz before switching the quote_total URL in the active phone profile to http://127.0.0.1:18994/api/tools/quote. Reload the supervised phone engine between calls. To roll back, restore its former quote_total URL and reload between calls.

The bridge registers quotation.ready and quotation.failed subscriptions for each call/session. Each registration verifies the private callback by signed challenge. Pricing uses the existing CRM endpoint and token. The verified occurrence releases the HTTP tool result to the existing call worker. The CRM supplies the prices and coverage details. Its `quote-speech` configuration uses `template` for single-plan reference figures and `compare_template` for variants. Leave `prehook` and `posthook` empty for conversational delivery. Xiaocui answers a prepared default quote with the price, connects a revision to the caller’s requested change, and gives a comparison in one turn.

A replacement releases the previous waiting request as superseded. Its provider job may finish later. A single-option comparison with a matching preceding plan and pricing context keeps that job and submits both options through the CRM comparison API. The caller receives the native comparison after both callbacks. Complete comparison requests use the existing CRM batch operation. The bridge adds no simulated delay. Callback receipts appear in journalctl --user -u golive-quotation-events; identifiers are opaque.

[Replay the archived simulator recordings and callback timeline](../../../demos/quotation-events/timeline.html).

## Call Journal

Open a call and select Quotation. The MCP rows show subscription verification, pricing requests, event publication, accepted callbacks and release of the tool response. Incremental comparisons also record the request they are waiting for. Select a timestamp to hear the surrounding audio. A callback marks delivery to the bridge. The transcript and playback timeline show when Xiaocui actually spoke.

The bridge's journal-events-dir flag points to the quotation-events subdirectory of the Journal data directory. Both services use the same private directory. Each call/session has its own JSONL file keyed by a hash of both identifiers. Rows contain timestamps, stages, opaque identifiers and outcome labels. The Journal reads the file when the call is opened, including for archived calls.
