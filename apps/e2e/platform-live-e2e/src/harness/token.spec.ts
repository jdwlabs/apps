import { describe, expect, it } from 'vitest';
import { userIdFromToken } from './token';

const token = (claims: object) =>
  `h.${Buffer.from(JSON.stringify(claims)).toString('base64url')}.s`;

describe('userIdFromToken', () => {
  it('reads the user_id claim', () => {
    expect(userIdFromToken(token({ user_id: 7 }))).toBe(7);
  });

  it('refuses a token without one', () => {
    expect(() => userIdFromToken(token({ sub: 'x' }))).toThrow(/user_id/);
  });
});
