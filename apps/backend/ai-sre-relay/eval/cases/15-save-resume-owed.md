### What Happened

1. **Map snapshot triggered `save hold`** — The console bridge paused world saving to take a map snapshot (normal backup operation).
2. **`save resume` never confirmed** — After the snapshot, the console bridge attempted to send `save resume`, but the command was never acknowledged by the game server. […]

### Why the Server Isn't Responding to Pings

[…] The ping failures indicate the **wrapper cannot communicate with the server process** — likely the server is frozen, deadlocked, or the wrapper has a bug.

### Impact

**World saving is paused** […]
