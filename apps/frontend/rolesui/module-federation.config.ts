import { federationOptions } from '../../../tools/module-federation/webpack';
import {
  commonShared,
  remoteShared,
  sharedModules,
} from '../../../tools/module-federation/shared';

export default federationOptions({
  name: 'rolesui',
  exposes: {
    './Routes': 'apps/frontend/rolesui/src/app/remote-entry/entry.routes.ts',
  },
  // One AG Grid serves the whole page and must be the major this app was built
  // on, so a new major has to be released in all four frontends together.
  shared: sharedModules(commonShared, remoteShared, [
    '@angular/material/autocomplete',
    '@jdw/frontend-rolesui-feature-core',
    'ag-grid-angular',
  ]),
});
