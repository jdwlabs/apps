## Root Cause: Authentication failure — the exporter's NAS API key is no longer valid

[…] Every scrape of the exporter pod fails with a "not authenticated" error […]. This is a **permission/authentication error** — the NAS middleware rejects the exporter's credentials. […] […] […]

**Checked, healthy:** The exporter pod itself is `Running`, `Ready`, 0 restarts — the failure is entirely in the authentication to the external NAS, not in the exporter process.
