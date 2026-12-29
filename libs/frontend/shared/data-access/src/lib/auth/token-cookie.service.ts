import { DOCUMENT, inject, Injectable } from '@angular/core';

const NAME = 'jwtToken';
// Anchored to the start or a separator so a longer name ending in the same
// letters never matches.
const PATTERN = new RegExp(`(?:^${NAME}|;\\s*${NAME})=(.*?)(?:;|$)`);
const EXPIRED = 'Expires=Thu, 01 Jan 1970 00:00:01 GMT;';

@Injectable({
  providedIn: 'root',
})
export class TokenCookieService {
  private document = inject(DOCUMENT);

  get(): string {
    const value = PATTERN.exec(this.document.cookie)?.[1];
    if (!value) {
      return '';
    }
    try {
      return decodeURIComponent(value);
    } catch {
      return value;
    }
  }

  set(token: string): void {
    this.document.cookie = `${NAME}=${encodeURIComponent(token)};Path=/;Secure;SameSite=Lax;`;
  }

  clear(): void {
    // Both forms: the cookie predates the explicit path option, so older
    // sessions carry a pathless copy that survives a scoped delete.
    this.document.cookie = `${NAME}=;${EXPIRED}SameSite=Lax;`;
    this.document.cookie = `${NAME}=;${EXPIRED}Path=/;SameSite=Lax;`;
  }
}
