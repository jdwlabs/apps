## Root Cause

**The NAS at `<address>` is unreachable from the exporter pod.** The exporter itself is healthy, but every call to the NAS middleware fails.
[…] The pod logs say that the connection to the NAS was lost because it closed unexpectedly […]

### Conclusion

The exporter pod is fine. The NAS is down, its middleware is not responding, or there is a network path failure between the pod and that address. The abnormal closure indicates the connection is being dropped, not a TLS or auth problem.

[…] Restarting the exporter pod will not fix this — the problem is on the NAS side or the network path. […]
