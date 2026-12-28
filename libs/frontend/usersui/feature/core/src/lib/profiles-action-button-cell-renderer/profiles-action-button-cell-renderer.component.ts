import {
  Component,
  DestroyRef,
  inject,
  ChangeDetectionStrategy,
} from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';

import { ICellRendererAngularComp } from 'ag-grid-angular';
import { ActivatedRoute, Router } from '@angular/router';
import { ICellRendererParams } from 'ag-grid-community';
import { MatIcon } from '@angular/material/icon';
import { MatIconButton } from '@angular/material/button';
import { MatTooltip } from '@angular/material/tooltip';
import { MatDialog } from '@angular/material/dialog';
import { ProfilesService } from '@jdw/frontend-usersui-data-access';
import { ProfileDialogComponent } from '../profile-dialog/profile-dialog.component';
import { Icon, Profile } from '@jdw/frontend-shared-util';
import { catchError, finalize, Observable, of } from 'rxjs';

@Component({
  selector: 'lib-profiles-action-button-cell-renderer',
  imports: [MatIcon, MatIconButton, MatTooltip],
  templateUrl: './profiles-action-button-cell-renderer.component.html',
  changeDetection: ChangeDetectionStrategy.Eager,
  styleUrl: './profiles-action-button-cell-renderer.component.scss',
})
export class ProfilesActionButtonCellRendererComponent implements ICellRendererAngularComp {
  private router: Router = inject(Router);
  private route = inject(ActivatedRoute);
  private dialog: MatDialog = inject(MatDialog);
  private params!: ICellRendererParams;
  private profilesService: ProfilesService = inject(ProfilesService);
  private destroyRef = inject(DestroyRef);
  private readingIcon = false;

  agInit(params: ICellRendererParams): void {
    this.params = params;
  }

  refresh(_: ICellRendererParams): boolean {
    return false;
  }

  viewUser(): void {
    const userId = this.params.data['userId'];
    this.router.navigate([`../user/${userId}`], { relativeTo: this.route });
  }

  editProfile(): void {
    const userId = this.params.data['userId'];
    this.router.navigate([`../profile/${userId}`], { relativeTo: this.route });
  }

  deleteProfile(): void {
    // Nothing covers the button until the dialog is up, so a second click would
    // open a second one.
    if (this.readingIcon) return;
    this.readingIcon = true;
    const profile = this.params.data;
    // A listed profile says whether it has an icon but does not carry the
    // image, and the dialog shows it.
    const icon$: Observable<Icon | null> = profile.icon
      ? this.profilesService
          .getIcon(profile.id)
          .pipe(catchError(() => of(profile.icon)))
      : of(null);
    icon$
      .pipe(
        takeUntilDestroyed(this.destroyRef),
        finalize(() => (this.readingIcon = false)),
      )
      .subscribe((icon) => this.confirmDelete({ ...profile, icon }));
  }

  private confirmDelete(profile: Profile): void {
    const dialogRef = this.dialog.open(ProfileDialogComponent, {
      data: {
        title: 'Delete Profile',
        type: 'readonly',
        action: 'delete',
        ...profile,
      },
      minWidth: '50%',
    });
    dialogRef.afterClosed().subscribe((result) => {
      if (result) {
        this.profilesService.deleteProfile(result.userId).subscribe({
          // ProfilesService already surfaces a snackbar on failure; this
          // just keeps a failed delete from going unhandled now that
          // errors are no longer swallowed silently.
          error: () => undefined,
        });
      }
    });
  }
}
