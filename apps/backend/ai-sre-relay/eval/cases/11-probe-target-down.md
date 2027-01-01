### Root cause

The deployment is rolling out a new blackbox exporter version. The new replica starts successfully and binds to its port, but its **liveness probe** is failing. After 3 consecutive probe failures kubelet sends **SIGTERM** to the container. […] a **crash loop** […]

The other replica is still on the old image and is healthy, confirming this is a **bad rollout** of the new version, not a cluster-wide or node-level issue. […]

### Why the liveness probe fails

The container logs show it is listening and loaded its config successfully, yet the health endpoint is not responding correctly under the new version — likely a regression in that image version (or a config incompatibility) […]
