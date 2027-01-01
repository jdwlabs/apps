package com.jdw.usersrole.controllers;

import com.jdw.usersrole.models.Role;
import com.jdw.usersrole.models.SecurityUser;
import com.jdw.usersrole.models.User;
import com.jdw.usersrole.models.UserRole;
import com.jdw.usersrole.repositories.RoleRepository;
import com.jdw.usersrole.repositories.UserRepository;
import com.jdw.usersrole.services.JwtService;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.MethodSource;
import org.junit.jupiter.params.provider.ValueSource;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.boot.test.web.server.LocalServerPort;
import org.springframework.http.HttpHeaders;
import org.springframework.http.HttpMethod;
import org.springframework.http.MediaType;
import org.springframework.security.crypto.password.PasswordEncoder;
import org.springframework.test.context.bean.override.mockito.MockitoBean;
import org.springframework.web.client.RestClient;

import java.nio.charset.StandardCharsets;
import java.util.HashMap;
import java.util.Map;
import java.util.Optional;
import java.util.Set;
import java.util.stream.Stream;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.mockito.ArgumentMatchers.any;
import static org.mockito.Mockito.never;
import static org.mockito.Mockito.verify;
import static org.mockito.Mockito.when;

@Tag("fast")
@Tag("integration")
@SpringBootTest(
        webEnvironment = SpringBootTest.WebEnvironment.RANDOM_PORT,
        properties = {
                "app.jwt.secret-key=bXl0dGVzdHNlY3JldGtleWZvcmpzb253d2VidG9rZW4xMjM0NTY3ODkwIC1uCg==",
                "app.public-sign-up.enabled=true"})
class PasswordRulesTests {
    private static final String OWN = "Password1!";
    private static final String AT_LIMIT = "Aa1!" + "x".repeat(68);
    private static final String OVER_LIMIT = AT_LIMIT + "y";
    // 44 characters, 84 bytes.
    private static final String OVER_LIMIT_IN_BYTES_ONLY = "Aa1!" + "é".repeat(40);
    // 38 characters, 72 bytes.
    private static final String AT_LIMIT_IN_BYTES = "Aa1!" + "é".repeat(34);

    private static final String TOO_LONG = "Password must be at most 72 bytes long";
    private static final String MANDATORY = "password is mandatory";
    private static final String POLICY_START = "Password must be at least 8 characters long";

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

    private User admin;

    @BeforeEach
    void setUp() {
        admin = user(1L, "admin@jdw.com", passwordEncoder.encode(OWN),
                Set.of(UserRole.builder().userId(1L).roleId(1L).build()));
        when(roleRepository.findById(1L)).thenReturn(Optional.of(Role.builder().id(1L).name("ADMIN").build()));
        when(userRepository.findByEmailAddress(admin.emailAddress())).thenReturn(Optional.of(admin));
        when(userRepository.findById(1L)).thenReturn(Optional.of(admin));
        when(userRepository.save(any(User.class))).thenAnswer(invocation -> invocation.getArgument(0));
    }

    private record Write(HttpMethod method, String path, boolean signedIn, int success) {
        @Override
        public String toString() {
            return method + " " + path;
        }
    }

    static Stream<Write> writes() {
        return Stream.of(
                new Write(HttpMethod.POST, "/auth/user", false, 201),
                new Write(HttpMethod.POST, "/api/users", true, 201),
                new Write(HttpMethod.PUT, "/api/users/1", true, 200));
    }

    @ParameterizedTest
    @MethodSource("writes")
    void aNewPasswordOver72BytesIsRefused(Write write) {
        for (String password : new String[]{OVER_LIMIT, OVER_LIMIT_IN_BYTES_ONLY}) {
            assertEquals(new Answer(400, Map.of("password", TOO_LONG)), write(write, password));
        }
        verify(userRepository, never()).save(any(User.class));
    }

    @ParameterizedTest
    @MethodSource("writes")
    void aNewPasswordOf72BytesIsAccepted(Write write) {
        assertEquals(write.success(), write(write, AT_LIMIT).status());
    }

    @ParameterizedTest
    @MethodSource("writes")
    void aNewPasswordWithinTheLimitStillAnswersToThePolicy(Write write) {
        Answer answer = write(write, AT_LIMIT_IN_BYTES);

        assertEquals(400, answer.status());
        assertEquals(true, String.valueOf(answer.body().get("password")).startsWith(POLICY_START));
    }

    // Repeated, because the order violations arrive in is not fixed.
    @ParameterizedTest
    @ValueSource(strings = {"", "   ", "\t\n", "\u001c", "\u2003", "                                                                                "})
    void aBlankPasswordIsReportedAsMissing(String blank) {
        for (Write write : writes().toList()) {
            assertEquals(new Answer(400, Map.of("password", MANDATORY)), write(write, blank));
        }
        assertEquals(new Answer(400, Map.of("password", MANDATORY)),
                send(HttpMethod.POST, "/auth/authenticate", false, credentials(admin.emailAddress(), blank)));
    }

    @ParameterizedTest
    @ValueSource(strings = {"\u00a0", "\u0085", "\u2007", "\u202f"})
    void aCharacterThatIsNotWhitespaceIsNotBlank(String password) {
        Answer answer = send(HttpMethod.POST, "/auth/authenticate", false,
                credentials(admin.emailAddress(), password));

        assertEquals(400, answer.status());
        assertEquals(true, String.valueOf(answer.body().get("password")).startsWith(POLICY_START));
    }

    @Test
    void anAccountWithALongerPasswordStillSignsInAndCanReplaceIt() {
        // A hash stored for a longer password covers its first 72 bytes.
        User holder = user(1L, "admin@jdw.com", passwordEncoder.encode(AT_LIMIT), admin.roles());
        when(userRepository.findByEmailAddress(holder.emailAddress())).thenReturn(Optional.of(holder));
        when(userRepository.findById(1L)).thenReturn(Optional.of(holder));

        assertEquals(200, send(HttpMethod.POST, "/auth/authenticate", false,
                credentials(holder.emailAddress(), OVER_LIMIT)).status());

        Map<String, String> update = credentials(holder.emailAddress(), OWN);
        update.put("currentPassword", OVER_LIMIT);
        assertEquals(200, send(HttpMethod.PUT, "/api/users/1", true, update).status());
    }

    private record Answer(int status, Map<?, ?> body) {
    }

    private Answer write(Write write, String password) {
        Map<String, String> body = credentials("new@jdw.com", password);
        if (write.method() == HttpMethod.PUT) {
            body.put("currentPassword", OWN);
        }
        return send(write.method(), write.path(), write.signedIn(), body);
    }

    private static Map<String, String> credentials(String emailAddress, String password) {
        Map<String, String> body = new HashMap<>();
        body.put("emailAddress", emailAddress);
        body.put("password", password);
        return body;
    }

    private Answer send(HttpMethod method, String path, boolean signedIn, Map<String, String> body) {
        var request = RestClient.create().method(method)
                .uri("http://localhost:" + port + path)
                .contentType(new MediaType(MediaType.APPLICATION_JSON, StandardCharsets.UTF_8));
        if (signedIn) {
            request.header(HttpHeaders.AUTHORIZATION,
                    "Bearer " + jwtService.generateToken(new SecurityUser(admin, roleRepository), "https://jdw.invalid"));
        }
        return request.body(body).exchange((sent, response) -> {
            int status = response.getStatusCode().value();
            return new Answer(status, status == 400 ? response.bodyTo(Map.class) : null);
        }, true);
    }

    private static User user(long id, String emailAddress, String hash, Set<UserRole> roles) {
        return User.builder().id(id).emailAddress(emailAddress).password(hash).status("ACTIVE").roles(roles).build();
    }
}
