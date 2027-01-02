package com.jdw.usersrole.configs;

import com.jdw.usersrole.models.SecurityUser;
import com.jdw.usersrole.models.User;
import com.jdw.usersrole.repositories.RoleRepository;
import com.jdw.usersrole.repositories.UserRepository;
import com.jdw.usersrole.services.JwtService;
import io.jsonwebtoken.Jwts;
import io.jsonwebtoken.io.Decoders;
import io.jsonwebtoken.security.Keys;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.Arguments;
import org.junit.jupiter.params.provider.MethodSource;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.boot.test.web.server.LocalServerPort;
import org.springframework.http.HttpHeaders;
import org.springframework.test.context.bean.override.mockito.MockitoBean;
import org.springframework.web.client.RestClient;

import java.util.Date;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.Set;
import java.util.TreeMap;
import java.util.stream.Stream;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.mockito.Mockito.when;

// Real filter chain and token verification; only the store is replaced.
@Tag("fast")
@Tag("integration")
@SpringBootTest(
        webEnvironment = SpringBootTest.WebEnvironment.RANDOM_PORT,
        properties = "app.jwt.secret-key=" + TokenAccountTests.SECRET)
class TokenAccountTests {
    // The checked-in parity fixtures: the token was minted by the Go library under this key.
    static final String SECRET = "bXl0dGVzdHNlY3JldGtleWZvcmpzb253d2VidG9rZW4xMjM0NTY3ODkwIC1uCg==";
    private static final String GO_MINTED_TOKEN = "eyJhbGciOiJIUzI1NiJ9.eyJhdWQiOiJodHRwOi8vbG9jYWxob3N0OjgwODAiLCJleHAiOjMzMTI0ODk2MDAsImlhdCI6MTczNTY4OTYwMCwiaXNzIjoiaHR0cDovL2xvY2FsaG9zdDo4MDgwL2F1dGgvYXV0aGVudGljYXRlIiwianRpIjoiNmEyZjFjMzQtOWI3ZS00ZDUxLThmMGEtMmM2ZDVlNGIzYTE5IiwibmJmIjoxNzM1Njg5NjAwLCJwcm9maWxlX2lkIjo3LCJyb2xlcyI6WyJBRE1JTiJdLCJzdWIiOiJwYXJpdHlAamR3LmNvbSIsInVzZXJfaWQiOjQyfQ.ko6vRk3iGxy_NsN2HQcZxr8CPhRll-8yFm85mh_gC7E"; // gitleaks:allow
    private static final String GO_SUBJECT = "parity@jdw.com";
    private static final long GO_USER_ID = 42L;
    private static final String EMAIL = "member@jdw.com";

    @LocalServerPort
    private int port;
    @Autowired
    private JwtService jwtService;
    @MockitoBean
    private UserRepository userRepository;
    @MockitoBean
    private RoleRepository roleRepository;

    private record Response(int status, Map<String, List<String>> headers, String body) {
    }

    @ParameterizedTest
    @MethodSource("ids")
    void aTokenFromThisServiceIsAcceptedForTheAccountItNames(long id) {
        User account = store(id, EMAIL);

        assertEquals(200, get(id, mint(account)).status());
    }

    static Stream<Long> ids() {
        return Stream.of(1L, Integer.MAX_VALUE + 1L);
    }

    @Test
    void aTokenFromThisServiceIsRefusedWhenItsAddressBelongsToAnotherAccount() {
        String token = mint(user(1L, EMAIL));
        store(2L, EMAIL);

        assertRefusedLikeAnyInvalidToken(2L, token);
    }

    @Test
    void aTokenFromTheGoServiceIsAcceptedForTheAccountItNames() {
        store(GO_USER_ID, GO_SUBJECT);

        assertEquals(200, get(GO_USER_ID, GO_MINTED_TOKEN).status());
    }

    @Test
    void aTokenFromTheGoServiceIsRefusedWhenItsAddressBelongsToAnotherAccount() {
        store(GO_USER_ID + 1, GO_SUBJECT);

        assertRefusedLikeAnyInvalidToken(GO_USER_ID + 1, GO_MINTED_TOKEN);
    }

    @ParameterizedTest(name = "{0}")
    @MethodSource("unusableIds")
    void aTokenWithoutAnIntegerUserIdIsRefused(String name, Map<String, Object> claims) {
        store(1L, EMAIL);

        assertRefusedLikeAnyInvalidToken(1L, signed(claims, System.currentTimeMillis() + 60_000));
    }

    static Stream<Arguments> unusableIds() {
        return Stream.of(
                Arguments.of("absent", Map.of()),
                Arguments.of("text", Map.of("user_id", "1")),
                Arguments.of("fraction", Map.of("user_id", 1.5)),
                Arguments.of("boolean", Map.of("user_id", true)),
                Arguments.of("list", Map.of("user_id", List.of(1))));
    }

    @Test
    void afterAnAddressChangeTheOldTokenIsRefusedAndANewOneIsAccepted() {
        String before = mint(user(1L, EMAIL));
        User renamed = store(1L, "renamed@jdw.com");

        assertEquals(401, get(1L, before).status());
        assertEquals(200, get(1L, mint(renamed)).status());
    }

    private void assertRefusedLikeAnyInvalidToken(long id, String token) {
        Response expired = get(id, signed(Map.of("user_id", id), System.currentTimeMillis() - 60_000));

        assertEquals(401, expired.status());
        assertEquals(expired, get(id, token));
    }

    private static User user(long id, String emailAddress) {
        return User.builder().id(id).emailAddress(emailAddress).password("unused").status("ACTIVE")
                .roles(Set.of()).build();
    }

    private User store(long id, String emailAddress) {
        User account = user(id, emailAddress);
        when(userRepository.findByEmailAddress(emailAddress)).thenReturn(Optional.of(account));
        when(userRepository.findById(id)).thenReturn(Optional.of(account));
        return account;
    }

    private String mint(User account) {
        return jwtService.generateToken(new SecurityUser(account, roleRepository), "https://jdw.invalid");
    }

    private static String signed(Map<String, Object> claims, long expiresAt) {
        return Jwts.builder()
                .claims(claims)
                .subject(EMAIL)
                .expiration(new Date(expiresAt))
                .signWith(Keys.hmacShaKeyFor(Decoders.BASE64.decode(SECRET)))
                .compact();
    }

    private Response get(long id, String token) {
        return RestClient.create()
                .get()
                .uri("http://localhost:" + port + "/api/users/" + id)
                .header(HttpHeaders.AUTHORIZATION, "Bearer " + token)
                .exchange((request, response) -> {
                    Map<String, List<String>> headers = new TreeMap<>(String.CASE_INSENSITIVE_ORDER);
                    response.getHeaders().forEach(headers::put);
                    headers.remove(HttpHeaders.DATE);
                    return new Response(response.getStatusCode().value(), headers,
                            new String(response.getBody().readAllBytes()));
                }, true);
    }
}
