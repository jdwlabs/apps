## Root Cause

**The PodMonitor `<log-collector>` in the monitoring namespace is drifting out of sync, and it's the only resource causing the `OutOfSync` status.** […] Of 100+ managed resources, every single one is `Synced` except one. […]

### What's happening

ArgoCD applies the desired PodMonitor spec → the Prometheus operator reconciles and modifies the PodMonitor (e.g., status or spec fields as it binds it to Prometheus) → on the next comparison ArgoCD detects drift → auto-sync re-applies → repeat. This is a classic resource-drift / "fighting for control" loop.

### Fix

Add an `ignoreDifferences` rule to the application for the PodMonitor (or exclude it from ArgoCD management if the Prometheus operator owns it). […]
