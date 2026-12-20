# Prompt Ledger

Structured record of prompt-critic experiments, pre-run predictions, actual outputs, and observed gaps.

---

## Entry 001 — 2026-12-17: `suggest a powerful new swarm`

### Base Prompt
> `suggest a powerful new swarm`

### Variants Evaluated

| Variant | Key Lever | Predicted Output | Predicted Failure |
|---|---|---|---|
| **A. Expected-Value Kill-Bar Tournament** | Scoring rule (`S = (Speedup × Generality) / (Days × Failure Surface)` + mandatory 2:1 kill ratio) | Lean 4–5 worker execution swarm scoped to ship a Stage 0→1 vertical slice in `cove` within 72h. | Over-optimizes for day-1 PR landability and prematurely kills paradigm-shifting inversions. |
| **B. Blind-Partitioned Context Swarm** *(Selected)* | Information given to each persona (4 firewalled context cells + post-lock `bridge-arbitrator`) | Non-obvious cross-paradigm swarm topology that breaks Round-1 shared-doc monoculture and surfaces independent architectural inversions. | Cells talk past each other with incompatible interfaces or reinvent mechanisms already disproved elsewhere, costing an extra reconciliation round. |
| **C. Executable Falsification Market** | Debate protocol (Stake-and-Spike: every claim requires a runnable 15-min `$TMPDIR` probe + numeric kill bar) | High-velocity empirical engine turning contested M4 Max/Go/VZ claims into measured PASS/FAIL ground truth and reference code in ~30m. | Collapses into micro-benchmarking narrow primitives while missing higher-level reframes (live-session UX, strangler-fig inversion) that don't fit a 15-min probe. |

### Selection Rationale
Selected **Variant B** because Round 1 (`#9`–`#15`) already proved the swarm spontaneously runs empirical M4 Max probes, whereas `meta-observer` (`#15`) identified **shared-doc framing monoculture** as the #1 bottleneck. Variant B attacks that exact failure mode directly.

### Actual Output Produced
Designed **The Blind-Partitioned Inversion Swarm**: 4 firewalled cells (`silicon-substrate`, `proof-kernel`, `trap-inverter`, `live-flow`) + 1 post-lock `bridge-arbitrator` that mines **Blind Convergences** (primitives independently invented by ≥2 firewalled cells) and routes only **Irreconcilable Collisions** to 15-minute `$TMPDIR` spikes.

### Prediction vs. Actual Gap Analysis
1. **Hit:** The information-firewall lever cleanly dissolved the 3-tier dream-doc monoculture and introduced a stronger validity metric (**Blind Convergence** across firewalled cells) than consensus over a shared brief.
2. **Positive Surprise (Unpredicted Upside):** Designing Cell 3 (`trap-inverter`) to see *only* `red-team`'s 7 landmines (`#10`) surfaced a distinct new persona archetype — *constraint inversion* (turning each physical trap into a forced architectural invariant) — rather than standard defensive patching.
3. **Missed Failure Mode (Operational Blind Spot):** The 1-line failure prediction focused on semantic interface mismatch, but missed a **platform-level leakage hazard**: in `native_swarm`, all briefs and posts land on a shared public board. Without either separate channels (`swarm channel`) or spawning all 4 cells simultaneously with an explicit "do not call `read_board` during Phase 1" firewall rule, information leaks across cells and collapses the asymmetry.
4. **Actionable Prompt-Design Takeaway:** Whenever using an information-asymmetry lever in a shared-board swarm, explicitly encode **board-isolation mechanics** (simultaneous spawn + `read_board` prohibition in Phase 1, or per-cell channels) directly into the prompt template.
