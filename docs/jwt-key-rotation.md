# Rotating the JWT signing key

`usersrole` and `identity-service` mint tokens; both of them and
`profile-service` verify them. A token's `kid` header names the key that signed
it, so an old and a new key can both be accepted while old tokens expire.

## Settings

| Variable                | Read by     | Value                                                        |
| ----------------------- | ----------- | ------------------------------------------------------------ |
| `UR_JWT_SECRET_KEY`     | all three   | The unkeyed secret. Verifies, and mints, tokens with no kid. |
| `UR_JWT_KEYS`           | all three   | `[{"kid":"<id>","secret":"<base64>"}]`                       |
| `UR_JWT_SIGNING_KEY_ID` | the minters | The kid to mint with. Unset mints with the unkeyed secret.   |

- A token with a kid is checked only against that entry of `UR_JWT_KEYS`; a
  token without one only against `UR_JWT_SECRET_KEY`.
- A kid is 1 to 32 characters of `A-Z a-z 0-9 . _ -`, and is public. A date such
  as `2027-01` works. Never reuse one for a different secret.
- A secret is standard base64 of at least 32 bytes. The decoded length picks the
  algorithm: 32 to 47 bytes HS256, 48 to 63 HS384, 64 or more HS512.
- A service refuses to start on a key set or signing id it cannot use, or on one
  secret under two names (two kids, or a kid and the unkeyed secret): retiring
  one name would leave the secret accepted. The rotation never needs that.
- Settings are read at start, so a change takes effect only when the pods
  restart. `usersrole` starts with no key at all, and then signs nobody in.

## What each pod reports

Every service logs one line at start, with key ids and never key material:

```text
jwt keys: accepts unnamed key, 2027-01; signs with 2027-01
```

"Unnamed key" is `UR_JWT_SECRET_KEY`. `unnamed key only` means the pod read no
named key, whether `UR_JWT_KEYS` is missing, blank or misspelled; it is healthy
all the same. `profile-service` ends `signs nothing`. To check a step, read this
line from every pod of all three services and compare what each accepts.
`usersrole` reads `no key` and names `UR_JWT_SECRET_KEY` when that value is blank
or malformed and there is no named key.

## Before the first rotation

1. All three services run a release that reads `UR_JWT_KEYS`. Older releases
   ignore it and refuse tokens signed with a new key.
2. Their deployments pass `UR_JWT_KEYS`, and `UR_JWT_SIGNING_KEY_ID` for the two
   minters. Create a secret-store property before anything references it: a
   reference to a missing property fails the whole secret sync.

## Rotate

Do one environment at a time, and finish each step on every service before
starting the next.

1. **Add.** Generate 64 random bytes and write them straight into the secret
   store (`openssl rand -base64 64 | tr -d '\n'`). Keep the value out of
   terminals, shell history, tickets and chat. Add it to `UR_JWT_KEYS` for all
   three services, leaving `UR_JWT_SIGNING_KEY_ID` alone. Confirm every pod
   restarted, is healthy and logs the new kid as accepted. Do not go on until
   all of them list the same keys.
2. **Cut over.** Set `UR_JWT_SIGNING_KEY_ID` to the new kid on `usersrole` and
   `identity-service`. Confirm their pods log `signs with` the new kid, then
   sign in and check that the new token's header carries the
   kid and that each service accepts it.
3. **Wait** for the longest token lifetime (`UR_JWT_EXPIRATION_TIME_MS`,
   2 hours by default), counted from when the last minting pod restarted.
4. **Retire.** On the first rotation, remove `UR_JWT_SECRET_KEY` from all three
   services. Remove every reference to the stored secret first and the stored
   property only afterwards: a reference to a missing property fails the whole
   secret sync, which leaves the old Kubernetes Secret, and the old key, in
   place. On later rotations, remove the old entry from `UR_JWT_KEYS`. Confirm
   every pod of all three services restarted and that its line no longer lists
   the retired key (`unnamed key` or the old kid). A pod accepts only the keys
   on that line, so this is what proves a token signed with the old key is
   refused. Trying an old token proves nothing: after the wait it has expired.

## If a service refuses to start

Stop. Its old pods keep serving, so do not delete or restart them. Read the
error in the new pod's log, then:

- **Step 1:** correct the entry, or take the new one out again. Nothing is
  signed with it yet.
- **Step 2:** set `UR_JWT_SIGNING_KEY_ID` back on that service. Leave the new key
  in `UR_JWT_KEYS`: the other service may already sign with it.
- **Step 4:** put the removed setting back, or correct the signing id. The old
  pod still accepts the old key until it is replaced. For a leaked key, correct
  the setting instead of putting the key back.

## Roll back

Before step 4, set `UR_JWT_SIGNING_KEY_ID` back to its previous value, or unset
it if there was none. Keep the new key in `UR_JWT_KEYS` for one token lifetime
so the tokens it signed stay valid.

After step 2, do not roll a service back to a release without key id support: it
refuses every token signed with the new key.

## A leaked key

Skip the wait: add a new key, cut over and retire the leaked one. Everyone
holding a token signed with it has to sign in again.
