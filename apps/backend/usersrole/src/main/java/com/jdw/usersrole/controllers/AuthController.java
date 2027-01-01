package com.jdw.usersrole.controllers;

import com.jdw.usersrole.dtos.AuthResponseDTO;
import com.jdw.usersrole.dtos.UserRequestDTO;
import com.jdw.usersrole.models.User;
import com.jdw.usersrole.services.AuthService;
import com.jdw.usersrole.services.UserService;
import com.jdw.usersrole.validation.NewPassword;
import jakarta.validation.Valid;
import jakarta.validation.groups.Default;
import lombok.extern.slf4j.Slf4j;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.http.HttpStatus;
import org.springframework.http.ResponseEntity;
import org.springframework.validation.annotation.Validated;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RequestBody;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
@RequestMapping("/auth")
@Slf4j
public class AuthController {
    private final AuthService authService;
    private final UserService userService;
    private final boolean publicSignUpEnabled;

    public AuthController(
            AuthService authService,
            UserService userService,
            @Value("${app.public-sign-up.enabled}") String publicSignUpEnabled) {
        this.authService = authService;
        this.userService = userService;
        // Compared as text: Spring's boolean conversion also accepts "yes" and
        // "TRUE", and refuses to start on a typo, which would take sign-in down.
        this.publicSignUpEnabled = "true".equals(publicSignUpEnabled);
    }

    @PostMapping("/authenticate")
    public ResponseEntity<AuthResponseDTO> authenticate(@Valid @RequestBody UserRequestDTO user) {
        log.trace("Authenticating user {}", user.emailAddress());
        AuthResponseDTO responseDTO = authService.authenticate(user);
        return ResponseEntity.ok(responseDTO);
    }

    @PostMapping("/user")
    public ResponseEntity<User> createUser(@Validated({Default.class, NewPassword.class}) @RequestBody UserRequestDTO user) {
        if (!publicSignUpEnabled) {
            // Refused before any lookup, so the answer never reveals whether the
            // address already has an account.
            log.info("A sign-up was refused because public sign-up is closed");
            return ResponseEntity.status(HttpStatus.FORBIDDEN).build();
        }
        log.trace("Creating user {}", user.emailAddress());
        User userCreated = userService.createUser(user);
        return ResponseEntity.status(HttpStatus.CREATED).body(userCreated);
    }
}
