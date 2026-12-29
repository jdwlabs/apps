function decodeBase64Url(segment: string): string {
  const base64 = segment.replace(/-/g, '+').replace(/_/g, '/');
  const remainder = base64.length % 4;
  if (remainder === 1) {
    throw new Error('Invalid base64url length');
  }
  const binary = atob(base64 + '='.repeat((4 - remainder) % 4));
  try {
    // atob yields one character per byte, so claims outside ASCII have to be
    // reassembled from UTF-8.
    return decodeURIComponent(
      Array.from(
        binary,
        (byte) => `%${byte.charCodeAt(0).toString(16).padStart(2, '0')}`,
      ).join(''),
    );
  } catch {
    return binary;
  }
}

/** Reads the claims without verifying the signature; throws if unreadable. */
export function decodeTokenPayload<T>(token: string): T {
  const payload = token.split('.')[1];
  if (payload === undefined) {
    throw new Error('Token has no payload');
  }
  return JSON.parse(decodeBase64Url(payload)) as T;
}
