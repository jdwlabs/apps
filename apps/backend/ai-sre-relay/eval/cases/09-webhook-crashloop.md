## Root Cause: Missing/Misconfigured TLS Secret

[…] The container is configured to serve HTTPS using certificate files mounted from a Kubernetes Secret. On every start, the container attempts to read these files, fails, and exits with an error after a few seconds. […]

### Recommended fix

Create or correct the Secret with keys `tls.crt` and `tls.key` […]

### Note on unrelated noise

The log fetch returned errors about an unreachable Kubernetes API server. Those are **certificate controller** logs, not from the webhook container, and are unrelated to this CrashLoopBackOff. The webhook container's own crash output was not retrievable […]
