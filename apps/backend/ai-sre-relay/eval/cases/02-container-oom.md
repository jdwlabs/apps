### Root Cause

**Container-level OOM kills, not node-level memory exhaustion.**

The node has plenty of available memory and MemoryPressure=False, so kubelet's eviction thresholds never trigger. The OOM kills are happening at the **container cgroup level** — individual processes exceeding their container memory limits. […]

The primary victim is one <bot> pod: its current memory usage exceeds its memory limit. […] All <bot> deployments share the same configuration […]. Many are already using memory at or over their limit […]

### Recommended Fix

1. **Immediate:** Increase the memory limit for all <bot> deployments to about twice the current value (given the observed usage). […]
2. **Investigate:** The <bot> application may have a memory leak — usage of several times the request suggests significant over-allocation. Review application memory profiling.
