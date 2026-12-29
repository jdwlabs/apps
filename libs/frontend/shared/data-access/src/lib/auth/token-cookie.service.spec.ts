import { TestBed } from '@angular/core/testing';
import { TokenCookieService } from './token-cookie.service';

const EXPIRED = 'Expires=Thu, 01 Jan 1970 00:00:01 GMT;';

describe('TokenCookieService', () => {
  let jar = '';
  let writes: string[] = [];
  let service: TokenCookieService;

  beforeEach(() => {
    jar = '';
    writes = [];
    Object.defineProperty(document, 'cookie', {
      configurable: true,
      get: () => jar,
      set: (value: string) => writes.push(value),
    });
    service = TestBed.inject(TokenCookieService);
  });

  afterEach(() => {
    Reflect.deleteProperty(document, 'cookie');
  });

  it.each([
    ['abc.def.ghi', 'abc.def.ghi'],
    ['', ''],
    ['a b;c=d,e"f\\g%h+i/j', 'a%20b%3Bc%3Dd%2Ce%22f%5Cg%25h%2Bi%2Fj'],
    ['é漢🙂', '%C3%A9%E6%BC%A2%F0%9F%99%82'],
    ["-_.!~*'()", "-_.!~*'()"],
  ])('writes the exact cookie string for %j', (token, encoded) => {
    service.set(token);

    expect(writes).toEqual([`jwtToken=${encoded};Path=/;Secure;SameSite=Lax;`]);
  });

  it('expires the pathless copy and then the scoped one', () => {
    service.clear();

    expect(writes).toEqual([
      `jwtToken=;${EXPIRED}SameSite=Lax;`,
      `jwtToken=;${EXPIRED}Path=/;SameSite=Lax;`,
    ]);
  });

  it.each([
    ['', ''],
    ['jwtToken=a', 'a'],
    ['jwtToken=', ''],
    ['jwtToken', ''],
    ['other=1; jwtToken=a; last=2', 'a'],
    ['other=1;jwtToken=a', 'a'],
    ['jwtTokenOld=x; xjwtToken=y; jwtToke=z', ''],
    ['jwtTokenOld=x; jwtToken=a', 'a'],
    ['jwtToken=first; jwtToken=second', 'first'],
    ['jwtToken=; jwtToken=second', ''],
    ['jwtToken=a=b==', 'a=b=='],
    ['jwtToken=a%20b%3Bc%F0%9F%99%82', 'a b;c🙂'],
    ['jwtToken=%E0%A4%A', '%E0%A4%A'],
    ['jwtToken="quoted"', '"quoted"'],
    ['x=jwtToken=a', ''],
  ])('reads %j as %j', (cookies, expected) => {
    jar = cookies;

    expect(service.get()).toBe(expected);
  });
});
