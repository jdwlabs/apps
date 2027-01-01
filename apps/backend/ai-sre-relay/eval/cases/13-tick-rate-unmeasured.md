**The alert is firing because the game server agent cannot connect to the game server to measure TPS.**

[…] last successful TPS measurement; connection lost; connection refused repeatedly; some minutes later the game server pod was recreated […]

### Configuration Error

The agent deployment has **incorrect connection settings**: the server address and port point at the wrong service. […] Since the direct connection fails, TPS measurement stops.

### Fix

Change the two settings to the in-cluster service name and port. […]
