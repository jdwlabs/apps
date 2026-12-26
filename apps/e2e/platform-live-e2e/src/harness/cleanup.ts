import type { Credentials } from './clients';

// The message goes into the reports, so no password or token may ride along. A
// parse error is replaced outright, since it quotes what it failed to read.
function describeError(error: unknown, password: string): string {
  if (error instanceof SyntaxError) return 'unreadable response or token';
  const message = error instanceof Error ? error.message : String(error);
  return (message.split('\n')[0] ?? '')
    .replaceAll(password, '<redacted>')
    .replace(/Bearer\s+\S+|eyJ[\w.-]+/gi, '<redacted>');
}

// One account that cannot be cleaned up must still be named, and must not stop
// the rest from being removed.
export async function removeAccounts(
  accounts: readonly Credentials[],
  remove: (credentials: Credentials) => Promise<string[]>,
): Promise<string[]> {
  const leaks: string[] = [];
  for (const credentials of accounts) {
    try {
      leaks.push(...(await remove(credentials)));
    } catch (error) {
      leaks.push(
        `${credentials.emailAddress}: ${describeError(error, credentials.password)}`,
      );
    }
  }
  return leaks;
}
