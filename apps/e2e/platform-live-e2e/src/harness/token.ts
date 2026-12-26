export function userIdFromToken(token: string): number {
  const payload = token.split('.')[1] ?? '';
  const claims: unknown = JSON.parse(
    Buffer.from(payload, 'base64url').toString('utf8') || 'null',
  );
  const id = (claims as { user_id?: unknown } | null)?.user_id;
  const numeric = Number(id);
  if (!Number.isInteger(numeric) || numeric <= 0) {
    throw new Error('Token carries no user_id claim');
  }
  return numeric;
}
