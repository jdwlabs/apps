## Root cause: DNS resolution failure on node `<node>`

[…] **Exit code 6** = curl "Couldn't resolve host" — a DNS resolution failure. […] **Corroboration**: a node health check itself failed because a name resolved to no address — DNS resolution is broken on that node. […] **CoreDNS itself is healthy** […]. So the failure is **node-local** — its kubelet DNS config, `resolv.conf`, or CNI routing to the CoreDNS service IP — not a CoreDNS outage.
