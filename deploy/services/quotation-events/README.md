# Quotation callbacks on the phone service

Install the Linux build of ./cmd/quotation-events at ~/golive-telephony/bin/quotation-events-linux-amd64. Install the adjacent unit under ~/.config/systemd/user, run systemctl --user daemon-reload and enable it with systemctl --user enable --now golive-quotation-events. Check GET http://127.0.0.1:18994/readyz before switching the quote_total URL in the active phone profile to http://127.0.0.1:18994/api/tools/quote. Reload the supervised phone engine between calls. To roll back, restore its former quote_total URL and reload between calls.

The bridge registers quotation.ready and quotation.failed subscriptions for each call/session. Each registration verifies the private callback by signed challenge. Pricing uses the existing CRM endpoint and token. The verified occurrence releases the HTTP tool result to the existing call worker. The CRM quote-speech configuration selects template for a single plan and compare_template for a result containing variants.

A replacement releases the previous waiting request as superseded. Its provider job may finish later. A single-option comparison with a matching preceding plan and pricing context keeps that job and submits both options through the CRM comparison API. The caller receives the native comparison after both callbacks. Complete comparison requests use the existing CRM batch operation. The bridge adds no simulated delay. Callback receipts appear in journalctl --user -u golive-quotation-events; identifiers are opaque.

[Replay the archived simulator recordings and callback timeline](../../../demos/quotation-events/timeline.html).
