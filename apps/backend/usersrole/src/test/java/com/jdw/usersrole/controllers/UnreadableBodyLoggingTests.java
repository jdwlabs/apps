package com.jdw.usersrole.controllers;

import com.jdw.usersrole.repositories.UserRepository;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.extension.ExtendWith;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.ValueSource;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.boot.test.system.CapturedOutput;
import org.springframework.boot.test.system.OutputCaptureExtension;
import org.springframework.boot.test.web.server.LocalServerPort;
import org.springframework.http.MediaType;
import org.springframework.test.context.bean.override.mockito.MockitoBean;
import org.springframework.web.client.RestClient;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

@Tag("fast")
@Tag("integration")
@ExtendWith(OutputCaptureExtension.class)
@SpringBootTest(
        webEnvironment = SpringBootTest.WebEnvironment.RANDOM_PORT,
        properties = "app.jwt.secret-key=bXl0dGVzdHNlY3JldGtleWZvcmpzb253d2VidG9rZW4xMjM0NTY3ODkwIC1uCg==")
class UnreadableBodyLoggingTests {
    private static final String VALUE = "Sentinel1value";

    @LocalServerPort
    private int port;
    @MockitoBean
    private UserRepository userRepository;

    @ParameterizedTest
    @ValueSource(strings = {
            "{\"password\": " + VALUE + "}",
            "{\"password\": {\"" + VALUE + "\": 1}}",
            "\"" + VALUE + "\""})
    void onlyTheKindOfErrorIsLogged(String body, CapturedOutput output) {
        String answer = RestClient.create().post()
                .uri("http://localhost:" + port + "/auth/authenticate")
                .contentType(MediaType.APPLICATION_JSON)
                .body(body)
                .exchange((request, response) -> {
                    assertEquals(400, response.getStatusCode().value());
                    return new String(response.getBody().readAllBytes());
                }, true);

        assertEquals("Request body is invalid. Please check the format and try again.", answer);
        assertTrue(output.getAll().contains("Unreadable request body: "), "the refusal is not logged");
        assertFalse(output.getAll().contains(VALUE), "a log line repeats the request body");
    }
}
