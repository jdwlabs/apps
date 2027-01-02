package com.jdw.usersrole.controllers;

import com.jdw.usersrole.dtos.UserRequestDTO;
import com.jdw.usersrole.dtos.UserUpdateRequestDTO;
import com.jdw.usersrole.models.SecurityUser;
import com.jdw.usersrole.models.User;
import com.jdw.usersrole.services.UserService;
import com.jdw.usersrole.validation.NewPassword;
import jakarta.validation.Valid;
import jakarta.validation.groups.Default;
import jakarta.validation.constraints.NotEmpty;
import lombok.RequiredArgsConstructor;
import lombok.extern.slf4j.Slf4j;
import org.springframework.http.HttpStatus;
import org.springframework.http.ResponseEntity;
import org.springframework.security.access.prepost.PreAuthorize;
import org.springframework.security.core.annotation.AuthenticationPrincipal;
import org.springframework.validation.annotation.Validated;
import org.springframework.web.bind.annotation.*;

import java.util.List;

@RestController
@RequiredArgsConstructor
@RequestMapping("/api/users")
@Slf4j
// The Authorization header is declared on writes only because the published contract lists it.
public class UsersController {
    private final UserService userService;

    @PreAuthorize("hasAuthority('ADMIN')")
    @GetMapping
    public ResponseEntity<List<User>> getAllUsers(
            @RequestParam(defaultValue = "0") int page,
            @RequestParam(defaultValue = "100") int size) {
        log.trace("Getting all users: page={}, size={}", page, size);
        return ResponseEntity.ok(userService.getAllUsers(page, size));
    }

    @PreAuthorize("hasAuthority('ADMIN') or #userId == authentication.principal.getUserId()")
    @GetMapping("/{userId}")
    public ResponseEntity<User> getUserById(@PathVariable Long userId) {
        log.trace("Getting user with id {}", userId);
        User user = userService.getUserById(userId);
        return ResponseEntity.ok(user);
    }

    @PreAuthorize("hasAuthority('ADMIN') or #emailAddress == authentication.principal.getUsername()")
    @GetMapping("/email/{emailAddress}")
    public ResponseEntity<User> getUserByEmailAddress(@PathVariable String emailAddress) {
        log.trace("Getting user with email address {}", emailAddress);
        User user = userService.getUserByEmailAddress(emailAddress);
        return ResponseEntity.ok(user);
    }

    @PreAuthorize("hasAuthority('ADMIN')")
    @PostMapping
    public ResponseEntity<User> createUser(@Validated({Default.class, NewPassword.class}) @RequestBody UserRequestDTO user, @RequestHeader(name = "Authorization") String authorizationHeader, @AuthenticationPrincipal SecurityUser requester) {
        log.trace("Creating user {}", user.emailAddress());
        User userCreated = userService.createUser(user, requester.getUserId());
        return ResponseEntity.status(HttpStatus.CREATED).body(userCreated);
    }

    @PreAuthorize("hasAuthority('ADMIN') or #userId == authentication.principal.getUserId()")
    @PutMapping("/{userId}")
    public ResponseEntity<User> updateUser(@PathVariable Long userId, @Valid @RequestBody UserUpdateRequestDTO user, @RequestHeader(name = "Authorization") String authorizationHeader, @AuthenticationPrincipal SecurityUser requester) {
        log.trace("Updating user with id {}", userId);
        User userUpdated = userService.updateUser(userId, user, requester.getUserId());
        return ResponseEntity.ok(userUpdated);
    }

    @PreAuthorize("hasAuthority('ADMIN') or #userId == authentication.principal.getUserId()")
    @DeleteMapping("/{userId}")
    public ResponseEntity<User> deleteUser(@PathVariable Long userId, @RequestHeader(name = "Authorization") String authorizationHeader, @AuthenticationPrincipal SecurityUser requester) {
        log.trace("Deleting user with id {}", userId);
        userService.deleteUser(userId, requester.getUserId());
        return ResponseEntity.noContent().build();
    }

    @PreAuthorize("hasAnyAuthority('ADMIN', 'MANAGER')")
    @PutMapping("/{userId}/roles/grant")
    public ResponseEntity<User> grantRolesToUser(
            @PathVariable Long userId,
            @NotEmpty @RequestBody List<Long> roleIds,
            @RequestHeader(name = "Authorization") String authorizationHeader,
            @AuthenticationPrincipal SecurityUser requester) {
        log.trace("Granting roles {} to user with id {}", roleIds, userId);
        User updatedUser = userService.grantRolesToUser(userId, roleIds, requester.getUserId());
        return ResponseEntity.ok(updatedUser);
    }

    @PreAuthorize("hasAnyAuthority('ADMIN', 'MANAGER')")
    @PutMapping("/{userId}/roles/revoke")
    public ResponseEntity<User> revokeRolesFromUser(
            @PathVariable Long userId,
            @NotEmpty @RequestBody List<Long> roleIds,
            @RequestHeader(name = "Authorization") String authorizationHeader,
            @AuthenticationPrincipal SecurityUser requester) {
        log.trace("Revoking roles {} from user with id {}", roleIds, userId);
        User updatedUser = userService.revokeRolesFromUser(userId, roleIds, requester.getUserId());
        return ResponseEntity.ok(updatedUser);
    }
}
