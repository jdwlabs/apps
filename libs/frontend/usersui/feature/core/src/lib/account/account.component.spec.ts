import { ComponentFixture, TestBed } from '@angular/core/testing';
import { AccountComponent } from './account.component';
import { AuthService } from '@jdw/frontend-shared-data-access';
import { provideHttpClient } from '@angular/common/http';
import {
  HttpTestingController,
  provideHttpClientTesting,
} from '@angular/common/http/testing';
import { ENVIRONMENT } from '@jdw/frontend-shared-util';
import { ActivatedRoute, convertToParamMap } from '@angular/router';

describe('AccountComponent', () => {
  let component: AccountComponent;
  let fixture: ComponentFixture<AccountComponent>;

  beforeEach(async () => {
    await TestBed.configureTestingModule({
      imports: [AccountComponent],
      providers: [
        provideHttpClient(),
        provideHttpClientTesting(),
        {
          provide: ENVIRONMENT,
          useValue: ENVIRONMENT,
        },
        {
          provide: ActivatedRoute,
          useValue: {
            snapshot: {
              paramMap: convertToParamMap({ userId: '1' }),
            },
          },
        },
      ],
    }).compileComponents();

    fixture = TestBed.createComponent(AccountComponent);
    component = fixture.componentInstance;
    fixture.detectChanges();
  });

  it('should create', () => {
    expect(component).toBeTruthy();
  });

  describe('form validation', () => {
    it('requires email', () => {
      component.form.get('email')!.setValue('');
      expect(component.form.get('email')!.hasError('required')).toBe(true);
    });

    it('rejects invalid email format', () => {
      component.form.get('email')!.setValue('not-an-email');
      expect(component.form.get('email')!.hasError('pattern')).toBe(true);
    });

    it('requires password', () => {
      component.form.get('matchingPassword.password')!.setValue('');
      expect(
        component.form.get('matchingPassword.password')!.hasError('required'),
      ).toBe(true);
    });

    it('requires confirmPassword', () => {
      component.form.get('matchingPassword.confirmPassword')!.setValue('');
      expect(
        component.form
          .get('matchingPassword.confirmPassword')!
          .hasError('required'),
      ).toBe(true);
    });

    it('is invalid when empty', () => {
      expect(component.form.valid).toBe(false);
    });
  });

  const newPasswordFields = () =>
    ['password-field', 'confirm-password-field'].map((name) => {
      const field = (fixture.nativeElement as HTMLElement).querySelector(
        `[data-cy="${name}"]`,
      )!;
      return [
        field.querySelector('mat-label')!.textContent!.trim(),
        field.querySelector('input')!.getAttribute('autocomplete'),
      ];
    });

  describe('current password', () => {
    const field = () =>
      (fixture.nativeElement as HTMLElement).querySelector(
        '[data-cy="current-password-field"]',
      );

    // Recreates the component so that the signed-in id is known when it loads.
    function openAccount(signedInUserId: number) {
      vi.spyOn(
        TestBed.inject(AuthService),
        'getUserIdFromToken',
      ).mockReturnValue(signedInUserId);
      const http = TestBed.inject(HttpTestingController);
      http.match(() => true);
      fixture = TestBed.createComponent(AccountComponent);
      component = fixture.componentInstance;
      fixture.detectChanges();
      http
        .expectOne((request) => request.url.endsWith('/api/users/1'))
        .flush({ id: 1, emailAddress: 'user1@jdwkube.com' });
      fixture.detectChanges();
      return http;
    }

    function fillNewCredentials() {
      component.form.get('matchingPassword')!.setValue({
        password: 'N3w-Passw0rd!',
        confirmPassword: 'N3w-Passw0rd!',
      });
    }

    it('is required to save an existing account', () => {
      openAccount(1);
      fillNewCredentials();

      expect(component.form.valid).toBe(false);
      expect(component.form.get('currentPassword')!.hasError('required')).toBe(
        true,
      );
    });

    it("is sent with the update, whatever today's password rules say", () => {
      const http = openAccount(1);
      fillNewCredentials();
      component.form.get('currentPassword')!.setValue('old');

      component.onSubmit();

      const request = http.expectOne(
        (sent) => sent.method === 'PUT' && sent.url.endsWith('/api/users/1'),
      );
      expect(request.request.body).toEqual({
        emailAddress: 'user1@jdwkube.com',
        password: 'N3w-Passw0rd!',
        currentPassword: 'old',
      });
    });

    it('is offered to the password manager as the current one', () => {
      openAccount(1);

      const input = field()!.querySelector('input')!;
      expect(input.getAttribute('autocomplete')).toBe('current-password');
      expect(input.type).toBe('password');
    });

    it('is labelled for the account owner', () => {
      openAccount(1);

      expect(field()!.querySelector('mat-label')!.textContent!.trim()).toBe(
        'Current password',
      );
    });

    it('tells an admin whose password to enter on another account', () => {
      openAccount(2);

      expect(field()!.querySelector('mat-label')!.textContent!.trim()).toBe(
        'Your current password',
      );
    });

    it('is not confused with the new password', () => {
      openAccount(2);

      expect(newPasswordFields()).toEqual([
        ['New password', 'new-password'],
        ['Confirm new password', 'new-password'],
      ]);
    });

    it('is cleared by reset', () => {
      openAccount(1);
      component.form.get('currentPassword')!.setValue('old');

      component.onReset();

      expect(component.form.get('currentPassword')!.value).toBe('');
      expect(component.form.get('currentPassword')!.enabled).toBe(true);
    });
  });

  describe('adding an account', () => {
    beforeEach(() => {
      const route = TestBed.inject(ActivatedRoute);
      vi.spyOn(route.snapshot.paramMap, 'get').mockReturnValue(null);
      fixture = TestBed.createComponent(AccountComponent);
      component = fixture.componentInstance;
      fixture.detectChanges();
    });

    it('keeps saved passwords out of the new account', () => {
      expect(newPasswordFields()).toEqual([
        ['Enter your password', 'new-password'],
        ['Enter your confirm password', 'new-password'],
      ]);
    });

    it('neither shows nor requires a current password', () => {
      component.form.patchValue({
        email: 'new@jdwkube.com',
        matchingPassword: {
          password: 'N3w-Passw0rd!',
          confirmPassword: 'N3w-Passw0rd!',
        },
      });

      expect(component.form.valid).toBe(true);
      expect(
        (fixture.nativeElement as HTMLElement).querySelector(
          '[data-cy="current-password-field"]',
        ),
      ).toBeNull();
    });
  });
});
