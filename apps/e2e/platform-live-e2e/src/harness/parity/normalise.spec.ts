import { describe, expect, it } from 'vitest';
import { normalise } from './normalise';

describe('normalise', () => {
  it('replaces ids, times and tokens but keeps what they were', () => {
    const token = `h.${Buffer.from('{"user_id":1,"iss":"x"}').toString('base64url')}.s`;
    expect(
      normalise({
        id: 4,
        userId: 9,
        profileId: null,
        createdTime: 'now',
        timestamp: 1,
        jwtToken: token,
        birthdate: '1990-01-02T00:00:00.000+00:00',
      }),
    ).toEqual({
      id: '<id>',
      userId: '<id>',
      profileId: null,
      createdTime: '<time>',
      timestamp: '<time>',
      jwtToken: { claims: ['iss', 'user_id'] },
      birthdate: '1990-01-02',
    });
  });

  it('replaces run values and ids in prose and paths', () => {
    const substitutions = new Map([['parity-1-go', '<name>']]);
    expect(
      normalise(
        'Role parity-1-go not found with id 7 after 3 tries',
        substitutions,
      ),
    ).toBe('Role <name> not found with id <id> after 3 tries');
    expect(normalise({ path: '/api/profiles/12/address/12' })).toEqual({
      path: '/api/profiles/<id>/address/<id>',
    });
  });

  it('folds profile and profileId but not whether there is one', () => {
    const user = (extra: object) =>
      normalise({ emailAddress: 'a@example.com', ...extra });
    expect(user({ profile: null })).toEqual(user({ profileId: null }));
    expect(user({ profile: { id: 1 } })).toEqual(user({ profileId: 2 }));
    expect(user({ profile: null })).not.toEqual(user({ profileId: 2 }));
    expect(normalise({ profile: null })).toEqual({ profile: null });
  });

  it('reads a null claim as absent, and only then', () => {
    const claims = (value: object) =>
      normalise({
        jwtToken: `h.${Buffer.from(JSON.stringify(value)).toString('base64url')}.s`,
      });
    expect(claims({ sub: 'a', profile_id: null })).toEqual(
      claims({ sub: 'a' }),
    );
    expect(claims({ sub: 'a', profile_id: 3 })).not.toEqual(
      claims({ sub: 'a' }),
    );
  });

  it('keeps a real difference in a value', () => {
    expect(normalise({ status: 'ACTIVE' })).not.toEqual(
      normalise({ status: 'INACTIVE' }),
    );
  });
});
