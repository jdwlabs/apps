import { UserRole } from './role.model';

export type LoginUserRequest = {
  emailAddress: string;
  password: string;
};

export type CreateUserRequest = {
  emailAddress: string;
  password: string;
};

export type Address = {
  id: number;
  addressLine1: string;
  addressLine2: string;
  city: string;
  stateProvince: string;
  postalCode: string;
  country: string;
  profileId: number;
  createdByUserId: number;
  createdTime: string;
  modifiedByUserId: number;
  modifiedTime: string;
};

export type AddressRequest = {
  addressLine1: string;
  addressLine2: string;
  city: string;
  stateProvince: string;
  postalCode: string;
  country: string;
};

export type Icon = {
  id: number;
  profileId: number;
  // Absent from a profile listing, which carries the icon's metadata alone.
  icon?: string;
  createdByUserId: number;
  createdTime: string;
  modifiedByUserId: number;
  modifiedTime: string;
};

export type Profile = {
  id: number;
  firstName: string;
  middleName: string | null;
  lastName: string;
  birthdate: string;
  userId: number;
  addresses: Address[];
  icon: Icon | null;
  createdByUserId: number;
  createdTime: string;
  modifiedByUserId: number;
  modifiedTime: string;
};

export type AddProfile = {
  firstName: string;
  middleName: string;
  lastName: string;
  birthdate: string;
  userId: number;
};

export type EditProfile = {
  firstName: string;
  middleName: string;
  lastName: string;
  birthdate: string;
};

export type User = {
  id: number;
  emailAddress: string;
  password: string;
  status: string;
  roles: UserRole[];
  // Present on the JVM response only; the Go response carries profileId instead.
  profile?: Profile | null;
  profileId?: number | null;
  createdByUserId: number;
  createdTime: string;
  modifiedByUserId: number;
  modifiedTime: string;
};

export type AddUser = {
  emailAddress: string;
  password: string;
};

export type EditUser = {
  emailAddress: string;
  password: string;
  // The signed-in caller's own, also when an admin edits someone else.
  currentPassword: string;
};
