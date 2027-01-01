## Root Cause: hypervisor host <host> is severely memory-constrained

[…] Memory usage on <host> has been sustained around the alert threshold for over an hour, crossing it multiple times. […]

**`<host>` is the outlier.** All other hypervisor hosts are well below threshold […]. **This is genuine memory pressure, not just disk cache.** Active memory is most of the total. Only a small part is available, and most of that is reclaimable cache. The host has almost no headroom. **Guest VMs on `<host>` are at risk.** […]

### Root cause

The hypervisor host <host> is running out of memory — nearly all of its RAM is actively consumed by the host and/or its guest VMs, leaving only a small part available.
