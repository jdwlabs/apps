import { inject, Injectable } from '@angular/core';
import { HttpClient, HttpErrorResponse } from '@angular/common/http';
import {
  CreateUserRequest,
  DecodedToken,
  getErrorMessage,
  getTooManySignInAttemptsMessage,
  INVALID_SIGN_IN_MESSAGE,
  LoginUserRequest,
  SIGN_UP_SUCCESS_MESSAGE,
  SUCCESS_SIGN_IN_MESSAGE,
  SUCCESS_SIGN_OUT_MESSAGE,
} from '@jdw/frontend-shared-util';
import { BehaviorSubject, catchError, EMPTY, Observable, tap } from 'rxjs';
import { ENVIRONMENT, Environment } from '@jdw/frontend-shared-util';
import { SnackbarService } from '../snackbar/snackbar.service';
import { decodeTokenPayload } from './decode-token-payload';
import { TokenCookieService } from './token-cookie.service';

@Injectable({
  providedIn: 'root',
})
export class AuthService {
  private http: HttpClient = inject(HttpClient);
  private snackbarService = inject(SnackbarService);
  private tokenCookie = inject(TokenCookieService);
  private environment: Environment = inject(ENVIRONMENT);
  private tokenSubject = new BehaviorSubject<string | null>(
    this.getToken() || null,
  );
  token$ = this.tokenSubject.asObservable();

  getToken() {
    return this.tokenCookie.get();
  }

  signIn(user: LoginUserRequest) {
    return this.http
      .post<{
        jwtToken: string;
      }>(`${this.environment.AUTH_BASE_URL}/auth/authenticate`, user)
      .pipe(
        tap((response) => {
          this.setToken(response.jwtToken);
          this.snackbarService.success(
            SUCCESS_SIGN_IN_MESSAGE,
            {
              variant: 'filled',
              autoClose: true,
            },
            true,
          );
        }),
        catchError((error) => this.handleSignInError(error)),
      );
  }

  signUp(user: CreateUserRequest) {
    return this.http
      .post(`${this.environment.AUTH_BASE_URL}/auth/user`, user)
      .pipe(
        tap(() => {
          this.snackbarService.success(
            SIGN_UP_SUCCESS_MESSAGE,
            {
              variant: 'filled',
              autoClose: true,
            },
            true,
          );
        }),
        catchError((error) => this.handleError(error)),
      );
  }

  handleSignInError(error: HttpErrorResponse) {
    let errorMessage = getErrorMessage(error);
    if (error.status === 400 || error.status === 401) {
      errorMessage = INVALID_SIGN_IN_MESSAGE;
    } else if (error.status === 429) {
      errorMessage = getTooManySignInAttemptsMessage(error);
    }
    this.snackbarService.error(
      errorMessage,
      {
        variant: 'filled',
        autoClose: false,
      },
      true,
    );
    return EMPTY;
  }

  handleError(error: HttpErrorResponse): Observable<never> {
    const errorMessage = getErrorMessage(error);
    this.snackbarService.error(
      errorMessage,
      {
        variant: 'filled',
        autoClose: false,
      },
      true,
    );
    return EMPTY;
  }

  signOut(showSnackbar = true): void {
    this.clearToken();
    if (showSnackbar) {
      this.snackbarService.success(
        SUCCESS_SIGN_OUT_MESSAGE,
        {
          variant: 'filled',
          autoClose: true,
        },
        true,
      );
    }
  }

  getDecodedToken(token?: string): DecodedToken | null {
    const jwt = token ?? this.getToken();
    if (!jwt) {
      return null;
    }
    try {
      return decodeTokenPayload<DecodedToken>(jwt);
    } catch {
      // A truncated or hand-edited cookie is reachable by any user, and the
      // header subscribes to this on every navigation.
      return null;
    }
  }

  isTokenExpired(token?: string): boolean {
    const decoded = this.getDecodedToken(token);
    if (!decoded?.exp) {
      return true;
    }
    return decoded.exp < Math.floor(Date.now() / 1000);
  }

  getUserIdFromToken(token?: string): string | number {
    return this.getDecodedToken(token)?.user_id ?? '';
  }

  private setToken(token: string): void {
    this.tokenCookie.set(token);
    this.tokenSubject.next(token);
  }

  private clearToken(): void {
    this.tokenCookie.clear();
    this.tokenSubject.next(null);
  }
}
