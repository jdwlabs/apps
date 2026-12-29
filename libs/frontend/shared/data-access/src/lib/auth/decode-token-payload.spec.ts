import { decodeTokenPayload } from './decode-token-payload';

describe('decodeTokenPayload', () => {
  // Each payload length leaves a different amount of padding to restore.
  it.each([
    ['eyJhIjoiIn0', { a: '' }],
    ['eyJhIjoieCJ9', { a: 'x' }],
    ['eyJhIjoieHkifQ', { a: 'xy' }],
  ])('decodes the unpadded payload %s', (payload, claims) => {
    expect(decodeTokenPayload(`h.${payload}.s`)).toEqual(claims);
  });

  it('accepts a payload that keeps its padding', () => {
    expect(decodeTokenPayload('h.e30=.s')).toEqual({});
  });

  it('decodes non-ASCII claims from the URL-safe alphabet', () => {
    expect(decodeTokenPayload('h.eyJhIjoiw6nmvKLwn5mCIH4_PiJ9.s')).toEqual({
      a: 'é漢🙂 ~?>',
    });
  });

  it('maps both URL-safe characters back', () => {
    expect(decodeTokenPayload('h.eyJhIjoifn4-P34_In0.s')).toEqual({
      a: '~~>?~?',
    });
  });

  it('falls back to single bytes when the payload is not UTF-8', () => {
    expect(decodeTokenPayload(`h.${btoa('{"a":"\xe9"}')}.s`)).toEqual({
      a: 'é',
    });
  });

  it.each(['h.e30', 'h.e30.s.extra'])(
    'reads only the second part of %s',
    (token) => {
      expect(decodeTokenPayload(token)).toEqual({});
    },
  );

  it.each([
    ['no payload part', 'one-part'],
    ['an empty string', ''],
    ['an empty payload', 'h..s'],
    ['an impossible length', 'h.abcde.s'],
    ['characters outside base64', 'h.!!!!.s'],
    ['surplus padding', 'h.e30==.s'],
    ['a payload that is not JSON', `h.${btoa('not json')}.s`],
  ])('throws on %s', (_case, token) => {
    expect(() => decodeTokenPayload(token)).toThrow();
  });
});
