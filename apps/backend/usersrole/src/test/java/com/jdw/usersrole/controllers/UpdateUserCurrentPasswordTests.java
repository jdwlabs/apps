package com.jdw.usersrole.controllers;

import com.jdw.usersrole.models.Role;
import com.jdw.usersrole.models.SecurityUser;
import com.jdw.usersrole.models.User;
import com.jdw.usersrole.models.UserRole;
import com.jdw.usersrole.repositories.RoleRepository;
import com.jdw.usersrole.repositories.UserRepository;
import com.jdw.usersrole.services.JwtService;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.extension.ExtendWith;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.MethodSource;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.boot.test.system.CapturedOutput;
import org.springframework.boot.test.system.OutputCaptureExtension;
import org.springframework.boot.test.web.server.LocalServerPort;
import org.springframework.http.HttpHeaders;
import org.springframework.http.MediaType;
import org.springframework.security.crypto.password.PasswordEncoder;
import org.springframework.test.context.bean.override.mockito.MockitoBean;
import org.springframework.web.client.RestClient;

import java.util.HashMap;
import java.util.Map;
import java.util.Optional;
import java.util.Set;
import java.util.stream.Stream;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.mockito.ArgumentMatchers.any;
import static org.mockito.Mockito.never;
import static org.mockito.Mockito.times;
import static org.mockito.Mockito.verify;
import static org.mockito.Mockito.when;

// Real filter chain, method security, validation, service and BCrypt; only the store is
// replaced, so "no write" is observable.
@Tag("fast")
@Tag("integration")
@ExtendWith(OutputCaptureExtension.class)
@SpringBootTest(
        webEnvironment = SpringBootTest.WebEnvironment.RANDOM_PORT,
        properties = {
                "app.jwt.secret-key=bXl0dGVzdHNlY3JldGtleWZvcmpzb253d2VidG9rZW4xMjM0NTY3ODkwIC1uCg==",
                // Every line this service writes; frameworks stay at their shipped levels.
                "logging.level.com.jdw=TRACE"})
class UpdateUserCurrentPasswordTests {
    private static final String OWN = "Password1!";
    private static final String ADMIN = "Overseer9#";
    private static final String WRONG = "Nemesis7?";
    private static final String NEW = "Replacement3$";
    // Fails today's policy, as a password stored before it may.
    private static final String LEGACY = "legacy";
    private static final String WEAK_NEW = "weakreplacement";

    private static final long TARGET_ID = 1L;
    private static final long ADMIN_ID = 2L;
    private static final long STRANGER_ID = 4L;
    private static final long ADMIN_ROLE_ID = 1L;

    private static final Map<String, Object> MANDATORY = Map.of("currentPassword", "currentPassword is mandatory");
    private static final Map<String, Object> INCORRECT = Map.of("currentPassword", "current password is incorrect");

    private enum Caller {SELF, ADMIN_USER, STRANGER}

    private enum Stored {NORMAL, LEGACY_PASSWORD, NOT_A_HASH, IMPOSSIBLE_COST, EMPTY}

    private record Case(String name, Caller caller, String newPassword, String current, Stored stored,
                        boolean targetGone, int status, Map<String, Object> body, String outcome) {
        @Override
        public String toString() {
            return name;
        }
    }

    static Stream<Case> cases() {
        return Stream.of(
                new Case("own account, missing", Caller.SELF, NEW, null, Stored.NORMAL, false, 400, MANDATORY, null),
                new Case("own account, empty", Caller.SELF, NEW, "", Stored.NORMAL, false, 400, MANDATORY, null),
                new Case("own account, blank", Caller.SELF, NEW, "   ", Stored.NORMAL, false, 400, MANDATORY, null),
                new Case("own account, wrong", Caller.SELF, NEW, WRONG, Stored.NORMAL, false, 400, INCORRECT, "refused"),
                new Case("own account, right", Caller.SELF, NEW, OWN, Stored.NORMAL, false, 200, null, "accepted"),
                new Case("own account, right but older than the policy", Caller.SELF, NEW, LEGACY,
                        Stored.LEGACY_PASSWORD, false, 200, null, "accepted"),
                new Case("admin with the target's password", Caller.ADMIN_USER, NEW, OWN, Stored.NORMAL, false,
                        400, INCORRECT, "refused"),
                new Case("admin with their own password", Caller.ADMIN_USER, NEW, ADMIN, Stored.NORMAL, false,
                        200, null, "accepted"),
                new Case("another non-admin", Caller.STRANGER, NEW, OWN, Stored.NORMAL, false, 403, null, null),
                new Case("another non-admin, wrong", Caller.STRANGER, NEW, WRONG, Stored.NORMAL, false,
                        403, null, null),
                new Case("unusable stored hash", Caller.SELF, NEW, OWN, Stored.NOT_A_HASH, false,
                        400, INCORRECT, "refused"),
                new Case("stored hash with an impossible cost", Caller.SELF, NEW, OWN, Stored.IMPOSSIBLE_COST, false,
                        400, INCORRECT, "refused"),
                new Case("empty stored hash", Caller.SELF, NEW, OWN, Stored.EMPTY, false, 400, INCORRECT, "refused"),
                new Case("missing target", Caller.ADMIN_USER, NEW, WRONG, Stored.NORMAL, true, 404, null, null),
                new Case("new password fails the policy", Caller.SELF, WEAK_NEW, OWN, Stored.NORMAL, false, 400,
                        null, null));
    }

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

    @ParameterizedTest(name = "{0}")
    @MethodSource("cases")
    void anUpdateRequiresTheCallersOwnPassword(Case testCase, CapturedOutput output) {
        User self = user(TARGET_ID, "self@jdw.com", storedHash(testCase.stored()), Set.of());
        User admin = user(ADMIN_ID, "admin@jdw.com", passwordEncoder.encode(ADMIN),
                Set.of(UserRole.builder().userId(ADMIN_ID).roleId(ADMIN_ROLE_ID).build()));
        User stranger = user(STRANGER_ID, "stranger@jdw.com", passwordEncoder.encode(OWN), Set.of());
        User caller = switch (testCase.caller()) {
            case SELF -> self;
            case ADMIN_USER -> admin;
            case STRANGER -> stranger;
        };
        when(roleRepository.findById(ADMIN_ROLE_ID))
                .thenReturn(Optional.of(Role.builder().id(ADMIN_ROLE_ID).name("ADMIN").build()));
        when(userRepository.findByEmailAddress(caller.emailAddress())).thenReturn(Optional.of(caller));
        when(userRepository.findById(caller.id())).thenReturn(Optional.of(caller));
        when(userRepository.findById(TARGET_ID))
                .thenReturn(testCase.targetGone() ? Optional.empty() : Optional.of(self));
        when(userRepository.save(any(User.class))).thenAnswer(invocation -> invocation.getArgument(0));

        Response response = put(caller, testCase.newPassword(), testCase.current());

        assertEquals(testCase.status(), response.status(), String.valueOf(response.body()));
        if (testCase.body() != null) {
            assertEquals(testCase.body(), response.body());
        }
        verify(userRepository, testCase.status() == 200 ? times(1) : never()).save(any(User.class));

        String logged = output.getAll();
        for (String secret : new String[]{OWN, ADMIN, WRONG, NEW, LEGACY + "\"", WEAK_NEW}) {
            assertFalse(logged.contains(secret), "a log line carries a password");
        }
        long checks = logged.lines().filter(line -> line.contains("A credential change was checked")).count();
        assertEquals(testCase.outcome() == null ? 0 : 1, checks);
        if (testCase.outcome() != null) {
            assertTrue(logged.contains("actorUserId=%d, targetUserId=%d, outcome=%s"
                    .formatted(caller.id(), TARGET_ID, testCase.outcome())), logged);
        }
    }

    private String storedHash(Stored stored) {
        return switch (stored) {
            case NORMAL -> passwordEncoder.encode(OWN);
            case LEGACY_PASSWORD -> passwordEncoder.encode(LEGACY);
            case NOT_A_HASH -> "not-a-hash";
            case IMPOSSIBLE_COST -> "$2a$99$" + "a".repeat(53);
            case EMPTY -> "";
        };
    }

    private static User user(long id, String emailAddress, String hash, Set<UserRole> roles) {
        return User.builder().id(id).emailAddress(emailAddress).password(hash).status("ACTIVE").roles(roles).build();
    }

    private record Response(int status, Object body) {
    }

    private Response put(User caller, String newPassword, String currentPassword) {
        Map<String, String> body = new HashMap<>();
        body.put("emailAddress", "new@jdw.com");
        body.put("password", newPassword);
        if (currentPassword != null) {
            body.put("currentPassword", currentPassword);
        }
        String token = jwtService.generateToken(new SecurityUser(caller, roleRepository), "https://jdw.invalid");
        return RestClient.create()
                .put()
                .uri("http://localhost:" + port + "/api/users/" + TARGET_ID)
                .header(HttpHeaders.AUTHORIZATION, "Bearer " + token)
                .contentType(MediaType.APPLICATION_JSON)
                .body(body)
                .exchange((request, response) -> {
                    int status = response.getStatusCode().value();
                    return new Response(status, status == 400 ? response.bodyTo(Map.class) : null);
                }, true);
    }
}
