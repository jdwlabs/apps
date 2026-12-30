package com.jdw.usersrole.controllers;

import com.jdw.usersrole.models.SecurityUser;
import com.jdw.usersrole.models.User;
import com.jdw.usersrole.repositories.RoleRepository;
import com.jdw.usersrole.repositories.UserRepository;
import com.jdw.usersrole.services.JwtService;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.boot.test.web.server.LocalServerPort;
import org.springframework.http.HttpHeaders;
import org.springframework.http.HttpMethod;
import org.springframework.http.MediaType;
import org.springframework.security.crypto.password.PasswordEncoder;
import org.springframework.test.context.bean.override.mockito.MockitoBean;
import org.springframework.web.client.RestClient;

import java.util.ArrayList;
import java.util.Map;
import java.util.Optional;
import java.util.Set;
import java.util.concurrent.Callable;
import java.util.concurrent.Executors;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.mockito.ArgumentMatchers.any;
import static org.mockito.Mockito.never;
import static org.mockito.Mockito.times;
import static org.mockito.Mockito.verify;
import static org.mockito.Mockito.when;

// Real filter chain, BCrypt and limiter. Each test uses its own account, and together
// they stay inside the replica's burst allowance except where one is after it.
@Tag("fast")
@Tag("integration")
@SpringBootTest(
        webEnvironment = SpringBootTest.WebEnvironment.RANDOM_PORT,
        properties = {
                "app.jwt.secret-key=bXl0dGVzdHNlY3JldGtleWZvcmpzb253d2VidG9rZW4xMjM0NTY3ODkwIC1uCg==",
                "app.sign-in-limit.mode=enforce"})
class SignInLimitTests {
    private static final String RIGHT = "Password1!";
    private static final String WRONG = "Nemesis7?";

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

    private record Answer(int status, String contentType, String retryAfter, String body) {
    }

    @Test
    void theSixthWrongPasswordIsRefusedUncheckedAlikeForKnownAndUnknownAddresses() {
        User known = account(1L, "known@jdw.com");
        var answers = new ArrayList<Answer>();
        for (String address : new String[]{known.emailAddress(), "nobody@jdw.com"}) {
            for (int i = 0; i < 5; i++) {
                assertEquals(401, signIn(address, WRONG, "203.0.113." + i).status());
            }
            // A claimed client address does not open a new count.
            answers.add(signIn(address, RIGHT, "198.51.100.7"));
        }

        Answer refused = answers.getFirst();
        assertEquals(429, refused.status());
        assertEquals("application/json", refused.contentType());
        assertEquals("30", refused.retryAfter());
        assertEquals("{\"retryAfterSeconds\":30}", refused.body());
        assertEquals(refused, answers.getLast());
        // Five checks each and nothing for the refused request.
        verify(userRepository, times(5)).findByEmailAddress(known.emailAddress());
    }

    @Test
    void signingInToALetterCaseVariantDoesNotClearTheCount() {
        account(4L, "cased@jdw.com");
        account(5L, "Cased@jdw.com");
        for (int i = 0; i < 4; i++) {
            assertEquals(401, signIn("cased@jdw.com", WRONG, null).status());
        }

        assertEquals(200, signIn("Cased@jdw.com", RIGHT, null).status());

        assertEquals(401, signIn("cased@jdw.com", WRONG, null).status());
        assertEquals(429, signIn("cased@jdw.com", RIGHT, null).status());
    }

    @Test
    void fiftyParallelWrongPasswordsCheckNoMoreThanFive() throws Exception {
        account(2L, "burst@jdw.com");
        var calls = new ArrayList<Callable<Integer>>();
        for (int i = 0; i < 50; i++) {
            calls.add(() -> signIn("burst@jdw.com", WRONG, null).status());
        }
        try (var pool = Executors.newFixedThreadPool(50)) {
            var statuses = new ArrayList<Integer>();
            for (var result : pool.invokeAll(calls)) {
                statuses.add(result.get());
            }
            assertTrue(statuses.stream().filter(status -> status == 401).count() <= 5, statuses.toString());
            assertTrue(statuses.stream().allMatch(status -> status == 401 || status == 429), statuses.toString());
        }
    }

    @Test
    void theCurrentPasswordCheckIsCountedByItselfAndSignInStaysOpen() {
        User self = account(3L, "self@jdw.com");
        String token = jwtService.generateToken(new SecurityUser(self, roleRepository), "https://jdw.invalid");
        for (int i = 0; i < 5; i++) {
            assertEquals(400, update(self, token, WRONG).status());
        }

        Answer refused = update(self, token, RIGHT);

        assertEquals(429, refused.status());
        assertEquals("{\"retryAfterSeconds\":30}", refused.body());
        verify(userRepository, never()).save(any(User.class));
        assertEquals(200, signIn(self.emailAddress(), RIGHT, null).status());

        String metrics = RestClient.create().get()
                .uri("http://localhost:" + port + "/actuator/prometheus")
                .retrieve()
                .body(String.class);
        assertTrue(metrics.contains("sign_in_refusals_total{"), metrics);
        assertFalse(metrics.contains("@jdw.com"), "a metric label carries an address");
    }

    private User account(long id, String emailAddress) {
        User user = User.builder().id(id).emailAddress(emailAddress).password(passwordEncoder.encode(RIGHT))
                .status("ACTIVE").roles(Set.of()).build();
        when(userRepository.findByEmailAddress(emailAddress)).thenReturn(Optional.of(user));
        when(userRepository.findById(id)).thenReturn(Optional.of(user));
        return user;
    }

    private Answer signIn(String emailAddress, String password, String forwardedFor) {
        return send(HttpMethod.POST, "/auth/authenticate",
                Map.of("emailAddress", emailAddress, "password", password), null, forwardedFor);
    }

    private Answer update(User user, String token, String currentPassword) {
        return send(HttpMethod.PUT, "/api/users/" + user.id(),
                Map.of("emailAddress", user.emailAddress(), "password", "Replacement3$",
                        "currentPassword", currentPassword), token, null);
    }

    private Answer send(HttpMethod method, String path, Map<String, String> body, String token,
                        String forwardedFor) {
        var request = RestClient.create().method(method)
                .uri("http://localhost:" + port + path)
                .contentType(MediaType.APPLICATION_JSON);
        if (token != null) {
            request.header(HttpHeaders.AUTHORIZATION, "Bearer " + token);
        }
        if (forwardedFor != null) {
            request.header("X-Forwarded-For", forwardedFor);
        }
        return request.body(body).exchange((sent, response) -> new Answer(
                response.getStatusCode().value(),
                response.getHeaders().getFirst(HttpHeaders.CONTENT_TYPE),
                response.getHeaders().getFirst(HttpHeaders.RETRY_AFTER),
                new String(response.getBody().readAllBytes())), true);
    }
}
