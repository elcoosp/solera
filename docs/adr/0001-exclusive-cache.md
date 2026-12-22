# ADR 0001: Exclusive (non-inclusive) cache residency

## Status

Proposed

## Context

Solera caches blocks across DRAM and NVMe. Two designs were considered:

1. **Inclusive**: every DRAM-resident block is also mirrored on NVMe. Simple, but duplicated bytes add no capacity — effective capacity is halved.
2. **Exclusive**: each block lives in exactly one tier at steady state. Demotion moves DRAM→NVMe (freeing DRAM), promotion moves NVMe→DRAM. Doubles effective capacity at the cost of one write per demotion.

Inspired by XPool's zero-redundancy pooling (arXiv:2612.05921), adapted to CPU-only DRAM+NVMe.

## Decision

Use **exclusive residency** as the default. Demotion writes the block to NVMe once and frees the DRAM copy. Inclusive mode is available as an opt-in policy flag for workloads where the write cost is unacceptable.

## Consequences

- **Positive**: effective DRAM capacity doubles; no wasted duplicate bytes.
- **Negative**: every demotion incurs one full-block NVMe write (write amplification). Write-heavy workloads may see net loss.
- **Negative**: kill -9 loses all DRAM-resident blocks (NVMe-resident blocks survive via segment log).
- **Mitigation**: the `internal/eval` simulator quantifies write amplification per workload so operators can choose the right mode.

## Related

- ADR 0002: segment log design
- `docs/architecture.md` section 7 (Policy) and section 10 (Evaluation)
