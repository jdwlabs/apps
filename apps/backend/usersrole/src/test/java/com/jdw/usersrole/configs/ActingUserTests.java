package com.jdw.usersrole.configs;

import com.jdw.usersrole.models.Address;
import com.jdw.usersrole.models.Profile;
import com.jdw.usersrole.models.Role;
import com.jdw.usersrole.models.SecurityUser;
import com.jdw.usersrole.models.User;
import com.jdw.usersrole.models.UserRole;
import com.jdw.usersrole.repositories.ProfileRepository;
import com.jdw.usersrole.repositories.RoleRepository;
import com.jdw.usersrole.repositories.UserRepository;
import com.jdw.usersrole.services.JwtService;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.EnumSource;
import org.mockito.ArgumentCaptor;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.boot.test.web.server.LocalServerPort;
import org.springframework.http.HttpHeaders;
import org.springframework.http.HttpMethod;
import org.springframework.http.MediaType;
import org.springframework.security.crypto.password.PasswordEncoder;
import org.springframework.test.context.bean.override.mockito.MockitoBean;
import org.springframework.web.client.RestClient;

import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.Set;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.mockito.ArgumentMatchers.any;
import static org.mockito.ArgumentMatchers.anyList;
import static org.mockito.Mockito.never;
import static org.mockito.Mockito.verify;
import static org.mockito.Mockito.when;

// The address in a token is looked up once, to authenticate. Here it stops being the
// caller's right after that, and the writes must still be made by the signed-in user.
@Tag("fast")
@Tag("integration")
@SpringBootTest(
        webEnvironment = SpringBootTest.WebEnvironment.RANDOM_PORT,
        properties = "app.jwt.secret-key=bXl0dGVzdHNlY3JldGtleWZvcmpzb253d2VidG9rZW4xMjM0NTY3ODkwIC1uCg==")
class ActingUserTests {
    private static final long ME = 1L;
    private static final long OTHER = 2L;
    private static final long PROFILE = 5L;
    private static final long ROLE = 3L;
    private static final String EMAIL = "member@jdw.com";
    private static final String MINE = "Password1!";
    private static final String THEIRS = "Overseer9#";

    private enum Session {CHANGED, MOVED_TO_ANOTHER_ACCOUNT}

    @LocalServerPort
    private int port;
    @Autowired
    private JwtService jwtService;
    @Autowired
    private PasswordEncoder passwordEncoder;
    @MockitoBean
    private UserRepository userRepository;
    @MockitoBean
    private RoleRepository roleRepository;
    @MockitoBean
    private ProfileRepository profileRepository;

    private User me;

    @BeforeEach
    void store() {
        me = account(ME, MINE);
        when(roleRepository.findById(1L))
                .thenReturn(Optional.of(Role.builder().id(1L).name("ADMIN").build()));
        when(roleRepository.findById(ROLE))
                .thenReturn(Optional.of(Role.builder().id(ROLE).name("MEMBER").build()));
        when(userRepository.findById(ME)).thenReturn(Optional.of(me));
    }

    @ParameterizedTest
    @EnumSource(Session.class)
    void anAccountUpdateChecksAndRecordsTheSignedInUser(Session change) {
        signInThen(change);
        when(userRepository.save(any(User.class))).thenAnswer(invocation -> invocation.getArgument(0));

        assertEquals(200, send(HttpMethod.PUT, "/api/users/" + ME, update(MINE)));

        ArgumentCaptor<User> saved = ArgumentCaptor.forClass(User.class);
        verify(userRepository).save(saved.capture());
        assertEquals(ME, saved.getValue().modifiedByUserId());
    }

    @ParameterizedTest
    @EnumSource(Session.class)
    void anotherAccountsPasswordDoesNotConfirmAnUpdate(Session change) {
        signInThen(change);

        assertEquals(400, send(HttpMethod.PUT, "/api/users/" + ME, update(THEIRS)));

        verify(userRepository, never()).save(any(User.class));
    }

    @ParameterizedTest
    @EnumSource(Session.class)
    @SuppressWarnings("unchecked")
    void aRoleGrantIsRecordedAsTheSignedInUsers(Session change) {
        signInThen(change);
        when(userRepository.grantRoles(anyList())).thenReturn(me);

        assertEquals(200, send(HttpMethod.PUT, "/api/users/" + ME + "/roles/grant", List.of(ROLE)));

        ArgumentCaptor<List<UserRole>> granted = ArgumentCaptor.forClass(List.class);
        verify(userRepository).grantRoles(granted.capture());
        assertEquals(ME, granted.getValue().getFirst().createdByUserId());
    }

    @ParameterizedTest
    @EnumSource(Session.class)
    void aProfileUpdateIsRecordedAsTheSignedInUsers(Session change) {
        signInThen(change);
        Profile profile = Profile.builder().id(PROFILE).userId(ME).createdByUserId(ME).build();
        when(profileRepository.findById(PROFILE)).thenReturn(Optional.of(profile));
        when(profileRepository.save(any(Profile.class))).thenAnswer(invocation -> invocation.getArgument(0));

        assertEquals(200, send(HttpMethod.PUT, "/api/profiles/" + PROFILE,
                Map.of("firstName", "A", "lastName", "B", "birthdate", "2000-01-01")));

        ArgumentCaptor<Profile> saved = ArgumentCaptor.forClass(Profile.class);
        verify(profileRepository).save(saved.capture());
        assertEquals(ME, saved.getValue().modifiedByUserId());
    }

    @ParameterizedTest
    @EnumSource(Session.class)
    void aNewAddressIsRecordedAsTheSignedInUsers(Session change) {
        signInThen(change);
        Profile profile = Profile.builder().id(PROFILE).userId(ME).build();
        when(profileRepository.findById(PROFILE)).thenReturn(Optional.of(profile));
        when(profileRepository.saveAddress(any(Address.class))).thenReturn(profile);

        assertEquals(200, send(HttpMethod.POST, "/api/profiles/" + PROFILE + "/address",
                Map.of("addressLine1", "1 Street", "city", "City", "stateProvince", "State",
                        "postalCode", "12345", "country", "Country")));

        ArgumentCaptor<Address> saved = ArgumentCaptor.forClass(Address.class);
        verify(profileRepository).saveAddress(saved.capture());
        assertEquals(ME, saved.getValue().createdByUserId());
        assertEquals(ME, saved.getValue().modifiedByUserId());
    }

    @ParameterizedTest
    @EnumSource(Session.class)
    void aNewRoleIsRecordedAsTheSignedInUsers(Session change) {
        signInThen(change);
        when(roleRepository.save(any(Role.class))).thenAnswer(invocation -> invocation.getArgument(0));

        assertEquals(201, send(HttpMethod.POST, "/api/roles", Map.of("name", "AUDITOR", "description", "Reads")));

        ArgumentCaptor<Role> saved = ArgumentCaptor.forClass(Role.class);
        verify(roleRepository).save(saved.capture());
        assertEquals(ME, saved.getValue().createdByUserId());
        assertEquals(ME, saved.getValue().modifiedByUserId());
    }

    @ParameterizedTest
    @EnumSource(Session.class)
    void aRoleUpdateIsRecordedAsTheSignedInUsers(Session change) {
        signInThen(change);
        when(roleRepository.save(any(Role.class))).thenAnswer(invocation -> invocation.getArgument(0));

        assertEquals(200, send(HttpMethod.PUT, "/api/roles/" + ROLE,
                Map.of("name", "MEMBER", "description", "Changed")));

        ArgumentCaptor<Role> saved = ArgumentCaptor.forClass(Role.class);
        verify(roleRepository).save(saved.capture());
        assertEquals(ME, saved.getValue().modifiedByUserId());
    }

    @ParameterizedTest
    @EnumSource(Session.class)
    @SuppressWarnings("unchecked")
    void addingUsersToTheElevatedRoleChecksAndRecordsTheSignedInUser(Session change) {
        signInThen(change);
        when(userRepository.hasAnyRole(ME, List.of(1L))).thenReturn(true);

        assertEquals(200, send(HttpMethod.PUT, "/api/roles/1/users/grant", List.of(ME)));

        ArgumentCaptor<List<UserRole>> granted = ArgumentCaptor.forClass(List.class);
        verify(roleRepository).grantUsers(granted.capture());
        assertEquals(ME, granted.getValue().getFirst().createdByUserId());
    }

    @ParameterizedTest
    @EnumSource(Session.class)
    @SuppressWarnings("unchecked")
    void removingUsersFromTheElevatedRoleChecksTheSignedInUser(Session change) {
        signInThen(change);
        when(userRepository.hasAnyRole(ME, List.of(1L))).thenReturn(true);

        assertEquals(200, send(HttpMethod.PUT, "/api/roles/1/users/revoke", List.of(ME)));

        ArgumentCaptor<List<UserRole>> revoked = ArgumentCaptor.forClass(List.class);
        verify(roleRepository).revokeUsers(revoked.capture());
        assertEquals(ME, revoked.getValue().getFirst().createdByUserId());
    }

    private void signInThen(Session change) {
        Optional<User> afterwards = change == Session.CHANGED
                ? Optional.empty()
                : Optional.of(account(OTHER, THEIRS));
        when(userRepository.findByEmailAddress(EMAIL)).thenReturn(Optional.of(me), afterwards);
    }

    private User account(long id, String password) {
        return User.builder().id(id).emailAddress(EMAIL).password(passwordEncoder.encode(password)).status("ACTIVE")
                .roles(Set.of(UserRole.builder().userId(id).roleId(1L).build())).build();
    }

    private static Map<String, String> update(String currentPassword) {
        return Map.of("emailAddress", "new@jdw.com", "password", "Replacement3$", "currentPassword", currentPassword);
    }

    private int send(HttpMethod method, String path, Object body) {
        String token = jwtService.generateToken(new SecurityUser(me, roleRepository), "https://jdw.invalid");
        return RestClient.create()
                .method(method)
                .uri("http://localhost:" + port + path)
                .header(HttpHeaders.AUTHORIZATION, "Bearer " + token)
                .contentType(MediaType.APPLICATION_JSON)
                .body(body)
                .exchange((request, response) -> response.getStatusCode().value(), true);
    }
}
