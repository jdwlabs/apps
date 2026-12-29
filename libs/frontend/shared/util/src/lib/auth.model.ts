export interface DecodedToken {
  iss?: string;
  sub?: string;
  aud?: string[] | string;
  exp?: number;
  nbf?: number;
  iat?: number;
  jti?: string;
  user_id?: string | number;
  profile_id?: string | number;
  roles?: string[];
}
