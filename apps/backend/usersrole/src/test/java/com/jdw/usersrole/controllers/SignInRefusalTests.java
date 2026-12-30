package com.jdw.usersrole.controllers;

import com.jdw.usersrole.models.User;
import com.jdw.usersrole.repositories.UserRepository;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.boot.test.web.server.LocalServerPort;
import org.springframework.http.HttpHeaders;
import org.springframework.http.MediaType;
import org.springframework.security.crypto.password.PasswordEncoder;
import org.springframework.test.context.bean.override.mockito.MockitoBean;
import org.springframework.web.client.RestClient;

import java.util.Map;
import java.util.Optional;
import java.util.Set;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.mockito.Mockito.when;

@Tag("fast")
@Tag("integration")
@SpringBootTest(
        webEnvironment = SpringBootTest.WebEnvironment.RANDOM_PORT,
        properties = "app.jwt.secret-key=bXl0dGVzdHNlY3JldGtleWZvcmpzb253d2VidG9rZW4xMjM0NTY3ODkwIC1uCg==")
class SignInRefusalTests {
    @LocalServerPort
    private int port;
    @Autowired
    private PasswordEncoder passwordEncoder;
    @MockitoBean
    private UserRepository userRepository;

    private record Answer(int status, String contentType, String reason, String body) {
    }

    @Test
    void everyRefusedSignInGetsOneAnswer() {
        User user = User.builder().id(1L).emailAddress("known@jdw.com")
                .password(passwordEncoder.encode("Password1!")).status("ACTIVE").roles(Set.of()).build();
        when(userRepository.findByEmailAddress(user.emailAddress())).thenReturn(Optional.of(user));

        Answer wrongPassword = signIn(user.emailAddress());

        assertEquals(new Answer(401, null, "Authentication Required", ""), wrongPassword);
        assertEquals(wrongPassword, signIn("nobody@jdw.com"));
    }

    private Answer signIn(String emailAddress) {
        return RestClient.create().post()
                .uri("http://localhost:" + port + "/auth/authenticate")
                .contentType(MediaType.APPLICATION_JSON)
                .body(Map.of("emailAddress", emailAddress, "password", "Nemesis7?"))
                .exchange((request, response) -> new Answer(
                        response.getStatusCode().value(),
                        response.getHeaders().getFirst(HttpHeaders.CONTENT_TYPE),
                        response.getHeaders().getFirst("Access-Denied-Reason"),
                        new String(response.getBody().readAllBytes())), true);
    }
}
