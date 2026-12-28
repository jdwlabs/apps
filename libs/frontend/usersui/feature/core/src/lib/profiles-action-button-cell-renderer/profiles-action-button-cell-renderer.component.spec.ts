import { ComponentFixture, TestBed } from '@angular/core/testing';
import { ProfilesActionButtonCellRendererComponent } from './profiles-action-button-cell-renderer.component';
import { ActivatedRoute } from '@angular/router';
import { provideHttpClient } from '@angular/common/http';
import { provideHttpClientTesting } from '@angular/common/http/testing';
import { ENVIRONMENT, Icon } from '@jdw/frontend-shared-util';
import { ProfilesService } from '@jdw/frontend-usersui-data-access';
import { MatDialog } from '@angular/material/dialog';
import { ICellRendererParams } from 'ag-grid-community';
import { of, Subject, throwError } from 'rxjs';

describe('ProfilesActionButtonCellRendererComponent', () => {
  let component: ProfilesActionButtonCellRendererComponent;
  let fixture: ComponentFixture<ProfilesActionButtonCellRendererComponent>;

  beforeEach(async () => {
    await TestBed.configureTestingModule({
      imports: [ProfilesActionButtonCellRendererComponent],
      providers: [
        {
          provide: ActivatedRoute,
          useValue: ActivatedRoute,
        },
        provideHttpClient(),
        provideHttpClientTesting(),
        {
          provide: ENVIRONMENT,
          useValue: {},
        },
      ],
    }).compileComponents();

    fixture = TestBed.createComponent(
      ProfilesActionButtonCellRendererComponent,
    );
    component = fixture.componentInstance;
    fixture.detectChanges();
  });

  it('should create', () => {
    expect(component).toBeTruthy();
  });

  describe('deleting from the listing', () => {
    let dialogData: () => unknown;
    let dialogCount: () => number;
    let getIcon: ReturnType<typeof vi.spyOn>;

    beforeEach(() => {
      const open = vi
        .spyOn(TestBed.inject(MatDialog), 'open')
        .mockReturnValue({ afterClosed: () => of(undefined) } as never);
      dialogData = () => open.mock.calls[0][1]?.data;
      dialogCount = () => open.mock.calls.length;
      getIcon = vi.spyOn(TestBed.inject(ProfilesService), 'getIcon');
    });

    it('reads the icon the listing leaves out before showing it', () => {
      const icon = { id: 3, profileId: 7, icon: 'aWNvbg==' } as Icon;
      getIcon.mockReturnValue(of(icon));
      component.agInit({
        data: { id: 7, icon: { id: 3, profileId: 7 } },
      } as ICellRendererParams);

      component.deleteProfile();

      expect(getIcon).toHaveBeenCalledWith(7);
      expect(dialogData()).toMatchObject({ id: 7, icon });
    });

    it('asks for no icon when the profile has none', () => {
      component.agInit({ data: { id: 7, icon: null } } as ICellRendererParams);

      component.deleteProfile();

      expect(getIcon).not.toHaveBeenCalled();
      expect(dialogData()).toMatchObject({ id: 7, icon: null });
    });

    it('still opens the dialog when the icon cannot be read', () => {
      getIcon.mockReturnValue(throwError(() => new Error('unavailable')));
      component.agInit({
        data: { id: 7, icon: { id: 3 } },
      } as ICellRendererParams);

      component.deleteProfile();

      expect(dialogData()).toMatchObject({ id: 7, icon: { id: 3 } });
    });

    it('opens one dialog for a second click while the icon is read', () => {
      const reading = new Subject<Icon>();
      getIcon.mockReturnValue(reading);
      component.agInit({
        data: { id: 7, icon: { id: 3 } },
      } as ICellRendererParams);

      component.deleteProfile();
      component.deleteProfile();
      reading.next({ id: 3 } as Icon);
      reading.complete();
      expect(getIcon).toHaveBeenCalledTimes(1);
      expect(dialogCount()).toBe(1);

      component.deleteProfile();
      expect(getIcon).toHaveBeenCalledTimes(2);
    });

    it('opens nothing once the list has been left', () => {
      const reading = new Subject<Icon>();
      getIcon.mockReturnValue(reading);
      component.agInit({
        data: { id: 7, icon: { id: 3 } },
      } as ICellRendererParams);

      component.deleteProfile();
      fixture.destroy();
      reading.next({ id: 3 } as Icon);

      expect(dialogCount()).toBe(0);
    });
  });
});
