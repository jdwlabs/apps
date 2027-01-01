## Root Cause: Missing secret `<secret>`

The rollout of the deployment is stuck because the container spec references a **Kubernetes Secret that does not exist** in its namespace. […] Both pods stuck in `Pending` with `CreateContainerConfigError`, because the secret `<secret>` was not found. […]

### Why it's stuck

With RollingUpdate, the new replicaset pod must become ready before the old one is scaled down. But the new pod can't start because the secret is missing. […]

### Fix

Create the missing secret in the namespace […] Or, if the secret was intended to reference a different existing secret, correct the `secretKeyRef` names in the deployment spec and roll out again.
