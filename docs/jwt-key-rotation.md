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
- A service refuses to start on a key set or signing id it cannot use. Settings
  are read at start, so a change takes effect only when the pods restart.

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
   restarted and is healthy.
2. **Cut over.** Set `UR_JWT_SIGNING_KEY_ID` to the new kid on `usersrole` and
   `identity-service`. Sign in and check that the new token's header carries the
   kid and that each service accepts it.
3. **Wait** for the longest token lifetime (`UR_JWT_EXPIRATION_TIME_MS`,
   2 hours by default), counted from when the last minting pod restarted.
4. **Retire.** On the first rotation, remove `UR_JWT_SECRET_KEY` from all three
   services. Afterwards, remove the old entry from `UR_JWT_KEYS`. Confirm every
   pod restarted: a token signed with the retired key is now refused.

## Roll back

Before step 4, set `UR_JWT_SIGNING_KEY_ID` back to its previous value, or unset
it if there was none. Keep the new key in `UR_JWT_KEYS` for one token lifetime
so the tokens it signed stay valid.

After step 2, do not roll a service back to a release without key id support: it
refuses every token signed with the new key.

## A leaked key

Skip the wait: add a new key, cut over and retire the leaked one. Everyone
holding a token signed with it has to sign in again.
