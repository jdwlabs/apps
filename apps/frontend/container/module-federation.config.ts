import { federationOptions } from '../../../tools/module-federation/webpack';
import {
  commonShared,
  sharedModules,
} from '../../../tools/module-federation/shared';

export default federationOptions({
  name: 'container',
  // One AG Grid serves the whole page and must be the major this app was built
  // on, so a new major has to be released in all four frontends together.
  shared: sharedModules(commonShared, [
    '@jdw/frontend-container-data-access',
    '@jdw/frontend-container-feature-core',
  ]),
});
