# MCP events in a quotation call

A caller can keep talking while the CRM prices a plan. On the phone service deployed on 1 December 2026, the async tool worker waits for a signed quotation callback. The call engine keeps listening and decides when to play the result.

```mermaid
sequenceDiagram
    actor Caller
    participant Engine as Xiaocui / call engine
    participant Tool as Async quote worker
    participant Bridge as Quotation bridge
    participant Hook as Private callback
    participant CRM as CRM pricing
    Caller->>Engine: 三者险两百万多少钱？
    Engine->>Tool: Start quote_total for 200万
    Tool->>Bridge: POST /api/tools/quote
    opt First quotation in this call and session
        loop quotation.ready and quotation.failed
            Bridge->>Bridge: events/subscribe via /mcp
            Bridge->>Hook: Signed verification challenge
            Hook-->>Bridge: Echo challenge
        end
    end
    par Pricing
        Bridge->>CRM: Price the requested plan
        opt Simulated latency for a revision or comparison
            CRM->>CRM: Wait 3,000–10,000 ms once per response
        end
        CRM-->>Bridge: Return CRM result
        Bridge->>Bridge: Store result under its job ID
        Bridge->>Hook: Signed ready or failed event with job ID
        Hook->>Hook: Verify signature, timestamp, subscription and job
        Hook-->>Bridge: Release waiting job once
    and Conversation while pricing is pending
        Caller->>Engine: 你叫什么名字？
        Engine-->>Caller: 我叫小翠。
    end
    Bridge-->>Tool: Return stored CRM result or error
    Tool-->>Engine: Eligible quotation result
    Engine-->>Caller: Play price when the caller yields the floor
```

The bridge and callback receiver share one loopback service on port 18994. The CRM listens on port 8791. The event carries identifiers. The HTTP tool response carries premium lines and totals. A failed delivery returns a tool error. [Bridge implementation](../../cmd/quotation-events/quote.go) · [Subscription and signature checks](../../cmd/quotation-events/events.go)

## When the caller changes the request

```mermaid
flowchart TD
    P["200万 pricing is pending"] --> R["不用两百万了，改成三百万"]
    P --> C["再和三百万比一下"]
    R --> S["Supersede the 200万 waiter and submit 300万"]
    S --> A["300万 callback accepted"]
    A --> T["Give the 300万 total in the context of the change"]
    S -.-> L["Late 200万 callback can finish its job without a readout"]
    C --> B["Retain the 200万 job and submit a CRM batch for 200万 and 300万"]
    B --> J["Wait for the original job and the batch callback in either order"]
    J --> V["Give both totals and their difference once"]
```

The CRM supplies the figures. With empty `quote-speech.prehook` and `posthook`, Xiaocui phrases the result using the caller’s question and the returned amounts. The single-plan `template` and the variant `compare_template` render reference figures for follow-up. A prepared default quote can go straight to the total.

The comparison diagram follows a caller adding one option while the earlier pricing context still matches. If the caller supplies both options in a single request, the CRM prices one batch and the bridge waits for one callback. In the deployed service, that batch callback covers all variants. The archived simulator timeline shows its per-tier callbacks alongside caller speech and Xiaocui’s playback. [Simulator timeline](../../demos/quotation-events/timeline.html) · [Deployment and rollback](../../deploy/services/quotation-events/README.md)
