import { Component, inject, ChangeDetectionStrategy } from '@angular/core';

import {
  AbstractControl,
  FormControl,
  FormGroup,
  ReactiveFormsModule,
  ValidationErrors,
  ValidatorFn,
  Validators,
} from '@angular/forms';
import {
  CONFIRM_PASSWORD_REQUIRED_VALIDATION_MESSAGE,
  CreateUserRequest,
  EMAIL_PATTERN_VALIDATION_MESSAGE,
  EMAIL_REQUIRED_VALIDATION_MESSAGE,
  EMAIL_VALIDATOR_PATTERN,
  ENVIRONMENT,
  PASSWORD_MATCH_VALIDATION_MESSAGE,
  PASSWORD_MIN_LENGTH_VALIDATION_MESSAGE,
  PASSWORD_PATTERN_VALIDATION_MESSAGE,
  PASSWORD_REQUIRED_VALIDATION_MESSAGE,
  PASSWORD_VALIDATOR_PATTERN,
} from '@jdw/frontend-shared-util';
import { ActivatedRoute, Router, RouterLink } from '@angular/router';
import { MatIconModule } from '@angular/material/icon';
import { MatButtonModule } from '@angular/material/button';
import { MatInputModule } from '@angular/material/input';
import { MatCardModule } from '@angular/material/card';
import { MAT_FORM_FIELD_DEFAULT_OPTIONS } from '@angular/material/form-field';
import { AuthService } from '@jdw/frontend-shared-data-access';

@Component({
  selector: 'lib-sign-up',
  imports: [
    MatInputModule,
    MatCardModule,
    RouterLink,
    MatButtonModule,
    MatIconModule,
    ReactiveFormsModule,
  ],
  providers: [
    {
      provide: MAT_FORM_FIELD_DEFAULT_OPTIONS,
      useValue: {
        subscriptSizing: 'dynamic',
      },
    },
  ],
  templateUrl: './sign-up.component.html',
  changeDetection: ChangeDetectionStrategy.Eager,
  styleUrl: './sign-up.component.scss',
})
export class SignUpComponent {
  hide = true;
  // An unset variable reaches the page as an unreplaced "$NAME" placeholder, so
  // only an explicit "true" shows the form.
  signUpOpen = inject(ENVIRONMENT).PUBLIC_SIGN_UP_ENABLED === 'true';
  signUpForm = new FormGroup({
    email: new FormControl('', {
      nonNullable: true,
      validators: [
        Validators.required,
        Validators.pattern(EMAIL_VALIDATOR_PATTERN),
      ],
    }),
    matchingPassword: new FormGroup(
      {
        password: new FormControl('', {
          nonNullable: true,
          validators: [
            Validators.required,
            Validators.minLength(8),
            Validators.pattern(PASSWORD_VALIDATOR_PATTERN),
          ],
        }),
        confirmPassword: new FormControl('', {
          nonNullable: true,
          validators: [
            Validators.required,
            Validators.minLength(8),
            Validators.pattern(PASSWORD_VALIDATOR_PATTERN),
          ],
        }),
      },
      { validators: this.passwordMatch() },
    ),
  });
  validationMessages = {
    email: [
      { type: 'required', message: EMAIL_REQUIRED_VALIDATION_MESSAGE },
      { type: 'pattern', message: EMAIL_PATTERN_VALIDATION_MESSAGE },
    ],
    password: [
      { type: 'required', message: PASSWORD_REQUIRED_VALIDATION_MESSAGE },
      {
        type: 'minlength',
        message: PASSWORD_MIN_LENGTH_VALIDATION_MESSAGE,
      },
      { type: 'pattern', message: PASSWORD_PATTERN_VALIDATION_MESSAGE },
    ],
    confirmPassword: [
      {
        type: 'required',
        message: CONFIRM_PASSWORD_REQUIRED_VALIDATION_MESSAGE,
      },
      {
        type: 'minlength',
        message: PASSWORD_MIN_LENGTH_VALIDATION_MESSAGE,
      },
      { type: 'pattern', message: PASSWORD_PATTERN_VALIDATION_MESSAGE },
    ],
    matchingPassword: [
      { type: 'passwordMatch', message: PASSWORD_MATCH_VALIDATION_MESSAGE },
    ],
  };
  private router = inject(Router);
  private authService = inject(AuthService);
  private route = inject(ActivatedRoute);

  signUp() {
    const emailControl = this.signUpForm.get('email');
    const matchingPasswordControl = this.signUpForm.get('matchingPassword');
    if (
      emailControl &&
      matchingPasswordControl &&
      emailControl.valid &&
      matchingPasswordControl.valid
    ) {
      const emailAddress = emailControl.value;
      const passwordControl = matchingPasswordControl.get('password');
      if (passwordControl) {
        const password = passwordControl.value;
        const user: CreateUserRequest = { emailAddress, password };
        this.authService.signUp(user).subscribe({
          next: () => {
            this.signUpForm.reset();
            this.router.navigate(['../sign-in'], { relativeTo: this.route });
          },
        });
      }
    }
  }

  passwordMatch(): ValidatorFn {
    return (control: AbstractControl): ValidationErrors | null => {
      const password = control.get('password')?.value;
      const confirmPassword = control.get('confirmPassword')?.value;
      const matches = password === confirmPassword;
      return !matches ? { passwordMatch: true } : null;
    };
  }

  getErrorMessage(formControlName: 'email' | 'matchingPassword') {
    for (const validation of this.validationMessages[formControlName]) {
      if (this.signUpForm.get(formControlName)?.hasError(validation.type)) {
        return validation.message;
      }
    }
    return '';
  }

  getPasswordErrorMessage(formControlName: 'password' | 'confirmPassword') {
    for (const validation of this.validationMessages[formControlName]) {
      if (
        this.signUpForm
          .get('matchingPassword')
          ?.get(formControlName)
          ?.hasError(validation.type)
      ) {
        return validation.message;
      }
    }
    return '';
  }
}
