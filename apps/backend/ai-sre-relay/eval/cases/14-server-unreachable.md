### Root Cause

**The game server process starts but fails to bind/listen on its UDP port.** The readiness probe gets "connection refused" because nothing is listening on that port.

[…] The **ext4 filesystem on the network volume likely encountered an error and remounted read-only**, preventing the server from writing world data, initializing networking, and responding to save commands (hence the unconfirmed save). […]
