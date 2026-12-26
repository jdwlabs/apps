import { ComponentFixture, TestBed } from '@angular/core/testing';
import { ProfileComponent } from './profile.component';
import { ActivatedRoute, convertToParamMap, Router } from '@angular/router';
import { DateAdapter } from '@angular/material/core';
import { HttpHeaders, provideHttpClient } from '@angular/common/http';
import {
  HttpTestingController,
  provideHttpClientTesting,
  TestRequest,
} from '@angular/common/http/testing';
import { ENVIRONMENT } from '@jdw/frontend-shared-util';

describe('ProfileComponent', () => {
  let component: ProfileComponent;
  let fixture: ComponentFixture<ProfileComponent>;
  let httpMock: HttpTestingController;

  beforeEach(async () => {
    await TestBed.configureTestingModule({
      imports: [ProfileComponent],
      providers: [
        {
          provide: ActivatedRoute,
          useValue: {
            snapshot: {
              paramMap: convertToParamMap({ userId: '1' }),
            },
          },
        },
        {
          provide: Router,
          useValue: { navigate: () => Promise.resolve(true) },
        },
        provideHttpClient(),
        provideHttpClientTesting(),
        {
          provide: ENVIRONMENT,
          useValue: ENVIRONMENT,
        },
      ],
    }).compileComponents();

    fixture = TestBed.createComponent(ProfileComponent);
    component = fixture.componentInstance;
    httpMock = TestBed.inject(HttpTestingController);
    fixture.detectChanges();
  });

  function flushProfileLookup(
    body: Parameters<TestRequest['flush']>[0],
    opts: { status: number; statusText: string; headers?: HttpHeaders },
  ) {
    const req = httpMock.expectOne((request) =>
      request.url.endsWith('/api/profiles/by-user/1'),
    );
    req.flush(body, opts);
  }

  it('should create', () => {
    expect(component).toBeTruthy();
  });

  describe('form validation', () => {
    function typeBirthdate(text: string) {
      const input: HTMLInputElement = fixture.nativeElement.querySelector(
        'input[formControlName="birthdate"]',
      );
      input.value = text;
      input.dispatchEvent(new Event('input'));
    }

    it('requires firstName', () => {
      component.form.get('firstName')!.setValue('');
      expect(component.form.get('firstName')!.hasError('required')).toBe(true);
    });

    it('requires lastName', () => {
      component.form.get('lastName')!.setValue('');
      expect(component.form.get('lastName')!.hasError('required')).toBe(true);
    });

    it('requires birthdate', () => {
      component.form.get('birthdate')!.setValue(null);
      expect(component.form.get('birthdate')!.hasError('required')).toBe(true);
    });

    it.each(['2024-02-30', 'not a date'])(
      'reports typed text %s as an invalid date',
      (text) => {
        typeBirthdate(text);
        const control = component.form.get('birthdate')!;
        expect(control.hasError('matDatepickerParse')).toBe(true);
        expect(component.getErrorMessage('birthdate')).toBe(
          'Birthdate must be a valid date',
        );
      },
    );

    it('reports a cleared birthdate as required', () => {
      typeBirthdate('2024-03-10');
      typeBirthdate('');
      expect(component.getErrorMessage('birthdate')).toBe(
        'Birthdate is required',
      );
    });

    it('middleName is optional', () => {
      component.form.get('middleName')!.setValue('');
      expect(component.form.get('middleName')!.hasError('required')).toBe(
        false,
      );
    });

    it('is invalid when required fields are empty', () => {
      expect(component.form.valid).toBe(false);
    });
  });

  describe('profile loading', () => {
    it('shows the Edit form when a profile already exists', () => {
      flushProfileLookup(
        {
          id: 1,
          firstName: 'John',
          middleName: null,
          lastName: 'Doe',
          birthdate: '1990-01-01',
          userId: 1,
        },
        { status: 200, statusText: 'OK' },
      );

      expect(component.type).toBe('Edit');
      expect(component.loadError).toBe(false);
      expect(component.form.get('firstName')?.value).toBe('John');
    });

    it('shows the Add form when the user has no profile yet', () => {
      // The genuine "no profile" response: a 404 with the
      // ResourceNotFoundException text/plain body.
      flushProfileLookup('Profile not found with id 1', {
        status: 404,
        statusText: 'Not Found',
        headers: new HttpHeaders({ 'content-type': 'text/plain' }),
      });

      expect(component.type).toBe('Add');
      expect(component.loadError).toBe(false);
    });

    it('shows an error state for a routing 404 with a different body', () => {
      // A gateway/routing 404 does not carry the backend's text/plain
      // ResourceNotFoundException body, so it must not be read as "no
      // profile".
      flushProfileLookup(
        { error: 'Not Found' },
        {
          status: 404,
          statusText: 'Not Found',
          headers: new HttpHeaders({ 'content-type': 'application/json' }),
        },
      );

      expect(component.type).toBe('Add');
      expect(component.loadError).toBe(true);
    });

    it('shows an error state for a 500', () => {
      flushProfileLookup(
        { message: 'Internal Server Error' },
        { status: 500, statusText: 'Internal Server Error' },
      );

      expect(component.loadError).toBe(true);
    });
  });

  describe('birthdate submission', () => {
    function fillRequiredFields() {
      component.form.patchValue({ firstName: 'John', lastName: 'Doe' });
    }

    function expectStoredBirthdate(birthdate: Date | null) {
      flushProfileLookup(
        {
          id: 1,
          firstName: 'John',
          middleName: null,
          lastName: 'Doe',
          birthdate: '1990-01-01',
          userId: 1,
        },
        { status: 200, statusText: 'OK' },
      );
      fillRequiredFields();
      component.form.get('birthdate')!.setValue(birthdate);
      component.onSubmit();

      const request = httpMock.expectOne((request) =>
        request.url.endsWith('/api/profiles/by-user/1'),
      );
      expect(request.request.method).toBe('PUT');
      expect(request.request.body.birthdate).toBe('2024-03-10');
      request.flush({ id: 1, userId: 1 });
    }

    it('stores a picked date on the selected calendar day', () => {
      expectStoredBirthdate(new Date(2024, 2, 10));
    });

    it('stores a typed date on the selected calendar day', () => {
      const adapter = fixture.debugElement.injector.get(DateAdapter);
      expectStoredBirthdate(adapter.parse('2024-03-10', null));
    });

    it('restores the loaded date on reset', () => {
      flushProfileLookup(
        {
          id: 1,
          firstName: 'John',
          middleName: null,
          lastName: 'Doe',
          birthdate: '1990-01-01',
          userId: 1,
        },
        { status: 200, statusText: 'OK' },
      );
      component.form.get('birthdate')!.setValue(new Date(2024, 2, 10));
      component.onReset();
      expect(component.form.get('birthdate')!.value).toEqual(
        new Date(1990, 0, 1),
      );
    });
  });
});
