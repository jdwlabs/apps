package com.jdw.usersrole.controllers;

import com.jdw.usersrole.repositories.RoleRepository;
import com.jdw.usersrole.repositories.UserRepository;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.boot.test.web.server.LocalServerPort;
import org.springframework.http.HttpStatus;
import org.springframework.http.HttpStatusCode;
import org.springframework.http.MediaType;
import org.springframework.test.context.bean.override.mockito.MockitoBean;
import org.springframework.web.client.RestClient;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.mockito.Mockito.verifyNoInteractions;

/** Boots with the sign-up setting left alone, as an environment that forgot it would. */
@Tag("fast")
@Tag("integration")
@SpringBootTest(webEnvironment = SpringBootTest.WebEnvironment.RANDOM_PORT)
class PublicSignUpDefaultTests {
    @LocalServerPort
    private int port;

    @MockitoBean
    private UserRepository userRepository;

    @MockitoBean
    private RoleRepository roleRepository;

    @Test
    void signUpIsRefusedBeforeAnyLookupWhenNothingConfiguresIt() {
        HttpStatusCode status = RestClient.create("http://localhost:" + port).post()
                .uri("/auth/user")
                .contentType(MediaType.APPLICATION_JSON)
                .body("{\"emailAddress\":\"stranger@example.com\",\"password\":\"P@ssw0rd!\"}")
                .exchange((request, response) -> response.getStatusCode());

        assertEquals(HttpStatus.FORBIDDEN, status);
        verifyNoInteractions(userRepository);
    }
}
