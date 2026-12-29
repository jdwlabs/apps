import { TestBed } from '@angular/core/testing';
import { jwtDecode } from 'jwt-decode';
import { CookieService } from 'ngx-cookie-service';
import { decodeTokenPayload } from './decode-token-payload';
import { TokenCookieService } from './token-cookie.service';

const VALUES = [
  'abc.def.ghi',
  '',
  'a b;c=d,e"f\\g%h+i/j',
  'é漢🙂',
  "-_.!~*'()",
];

function outcome(run: () => unknown): { value: unknown } | 'throws' {
  try {
    return { value: run() };
  } catch {
    return 'throws';
  }
}

describe('parity with the replaced packages', () => {
  let jar = '';
  let writes: string[] = [];

  beforeEach(() => {
    jar = '';
    writes = [];
    Object.defineProperty(document, 'cookie', {
      configurable: true,
      get: () => jar,
      set: (value: string) => writes.push(value),
    });
  });

  afterEach(() => {
    Reflect.deleteProperty(document, 'cookie');
  });

  it.each(VALUES)('writes the same set string for %j', (value) => {
    TestBed.inject(CookieService).set('jwtToken', value, {
      secure: true,
      path: '/',
    });
    TestBed.inject(TokenCookieService).set(value);

    expect(writes).toHaveLength(2);
    expect(writes[1]).toBe(writes[0]);
  });

  it('writes the same delete strings', () => {
    const library = TestBed.inject(CookieService);
    library.delete('jwtToken');
    library.delete('jwtToken', '/');
    TestBed.inject(TokenCookieService).clear();

    expect(writes).toHaveLength(4);
    expect(writes.slice(2)).toEqual(writes.slice(0, 2));
  });

  it.each([
    '',
    'jwtToken=a',
    'jwtToken=',
    'jwtToken',
    'other=1; jwtToken=a; last=2',
    'other=1;jwtToken=a',
    'jwtTokenOld=x; xjwtToken=y; jwtToke=z',
    'jwtTokenOld=x; jwtToken=a',
    'jwtToken=first; jwtToken=second',
    'jwtToken=; jwtToken=second',
    'jwtToken=a=b==',
    'jwtToken=a%20b%3Bc%F0%9F%99%82',
    'jwtToken=%E0%A4%A',
    'jwtToken="quoted"',
    'x=jwtToken=a',
  ])('reads the same value from %j', (cookies) => {
    jar = cookies;

    expect(TestBed.inject(TokenCookieService).get()).toBe(
      TestBed.inject(CookieService).get('jwtToken'),
    );
  });

  it('decodes or rejects each token the same way', () => {
    const encode = (bytes: Uint8Array) => btoa(String.fromCharCode(...bytes));
    const url = (text: string) =>
      encode(new TextEncoder().encode(text))
        .replace(/\+/g, '-')
        .replace(/\//g, '_')
        .replace(/=+$/, '');
    const payloads = [
      url('{"a":""}'),
      url('{"a":"x"}'),
      url('{"a":"xy"}'),
      url('{"a":"é漢🙂 ~?>"}'),
      url('{\r\n"a":"%41"\n}'),
      url('\uFEFF{}'),
      url('null'),
      url('7'),
      url('not json'),
      encode(Uint8Array.from([123, 34, 97, 34, 58, 34, 233, 34, 125])),
      'eyJ9=',
      'eyI',
      'e30=',
      'e30==',
      ' e30',
      'e3 0',
      '!!!!',
      'a',
      'abcde',
      '',
    ];
    const tokens = [
      '',
      'one-part',
      '.',
      '..',
      ...payloads.flatMap((payload) => [
        `h.${payload}`,
        `h.${payload}.s`,
        `h.${payload}.s.extra`,
      ]),
    ];

    for (const token of tokens) {
      expect(
        outcome(() => decodeTokenPayload(token)),
        token,
      ).toEqual(outcome(() => jwtDecode(token)));
    }
  });
});
