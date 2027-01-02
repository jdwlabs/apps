package com.jdw.usersrole.controllers;

import com.jdw.usersrole.dtos.UserRequestDTO;
import com.jdw.usersrole.dtos.UserUpdateRequestDTO;
import com.jdw.usersrole.models.User;
import com.jdw.usersrole.models.UserRole;
import com.jdw.usersrole.models.SecurityUser;
import com.jdw.usersrole.services.UserService;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.ExtendWith;
import org.mockito.InjectMocks;
import org.mockito.Mock;
import org.mockito.junit.jupiter.MockitoExtension;
import org.springframework.http.HttpStatus;
import org.springframework.http.ResponseEntity;

import java.sql.Timestamp;
import java.util.HashSet;
import java.util.List;
import java.util.Set;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.ArgumentMatchers.any;
import static org.mockito.Mockito.verify;
import static org.mockito.Mockito.when;

@ExtendWith(MockitoExtension.class)
@Tag("fast")
@Tag("unit")
class UsersControllerTests {
    private static final long REQUESTER_ID = 7L;

    @Mock
    private UserService userService;
    @Mock
    private SecurityUser requester;
    @InjectMocks
    private UsersController usersController;

    private User buildMockUser() {
        Set<UserRole> mockRoles = new HashSet<>();

        return User.builder()
                .id(1L)
                .emailAddress("user@jdw.com")
                .password("P@ssw0rd!")
                .status("ACTIVE")
                .roles(mockRoles)
                .profile(null)
                .createdByUserId(1L)
                .createdTime(new Timestamp(System.currentTimeMillis()))
                .modifiedByUserId(1L)
                .modifiedTime(new Timestamp(System.currentTimeMillis()))
                .build();
    }

    @Test
    void getAllUsers_shouldReturnListOfUsers() {
        User mockUser = buildMockUser();
        when(userService.getAllUsers(0, 100)).thenReturn(List.of(mockUser));

        ResponseEntity<List<User>> response = usersController.getAllUsers(0, 100);

        assertEquals(HttpStatus.OK, response.getStatusCode());
        assertNotNull(response.getBody());
        assertEquals(1, response.getBody().size());
        assertEquals(mockUser, response.getBody().getFirst());
    }

    @Test
    void getAllUsers_shouldPassThroughCustomPageAndSize() {
        User mockUser = buildMockUser();
        when(userService.getAllUsers(2, 25)).thenReturn(List.of(mockUser));

        ResponseEntity<List<User>> response = usersController.getAllUsers(2, 25);

        assertEquals(HttpStatus.OK, response.getStatusCode());
        assertNotNull(response.getBody());
        assertEquals(1, response.getBody().size());
        verify(userService).getAllUsers(2, 25);
    }

    @Test
    void getUserById_shouldReturnUser() {
        Long userId = 1L;
        User mockUser = buildMockUser();
        when(userService.getUserById(userId)).thenReturn(mockUser);

        ResponseEntity<User> response = usersController.getUserById(userId);

        assertEquals(HttpStatus.OK, response.getStatusCode());
        assertEquals(mockUser, response.getBody());
    }

    @Test
    void getUserByEmailAddress_shouldReturnUser() {
        String emailAddress = "user@jdw.com";
        User mockUser = buildMockUser();
        when(userService.getUserByEmailAddress(emailAddress)).thenReturn(mockUser);

        ResponseEntity<User> response = usersController.getUserByEmailAddress(emailAddress);

        assertEquals(HttpStatus.OK, response.getStatusCode());
        assertEquals(mockUser, response.getBody());
    }

    @Test
    void createUser_shouldReturnCreatedUser() {
        UserRequestDTO userRequest = new UserRequestDTO("user@jdw.com", "P@ssw0rd!");
        User createdUser = buildMockUser();
        when(requester.getUserId()).thenReturn(REQUESTER_ID);
        when(userService.createUser(any(UserRequestDTO.class), any(Long.class))).thenReturn(createdUser);

        ResponseEntity<User> response = usersController.createUser(userRequest, "Bearer token", requester);

        assertEquals(HttpStatus.CREATED, response.getStatusCode());
        assertEquals(createdUser, response.getBody());
    }

    @Test
    void updateUser_shouldReturnUpdatedUser() {
        Long userId = 1L;
        UserUpdateRequestDTO userRequest = new UserUpdateRequestDTO("user@jdw.com", "password", "current");
        User updatedUser = buildMockUser();
        when(requester.getUserId()).thenReturn(REQUESTER_ID);
        when(userService.updateUser(any(Long.class), any(UserUpdateRequestDTO.class), any(Long.class))).thenReturn(updatedUser);

        ResponseEntity<User> response = usersController.updateUser(userId, userRequest, "Bearer token", requester);

        assertEquals(HttpStatus.OK, response.getStatusCode());
        assertEquals(updatedUser, response.getBody());
    }

    @Test
    void deleteUser_shouldReturnNoContent() {
        Long userId = 1L;
        when(requester.getUserId()).thenReturn(REQUESTER_ID);

        ResponseEntity<User> response = usersController.deleteUser(userId, "Bearer token", requester);

        assertEquals(HttpStatus.NO_CONTENT, response.getStatusCode());
        verify(userService).deleteUser(userId, REQUESTER_ID);
    }

    @Test
    void grantRolesToUser_shouldReturnUpdatedUser() {
        Long userId = 1L;
        List<Long> roleIds = List.of(2L, 3L);
        User updatedUser = buildMockUser();

        when(requester.getUserId()).thenReturn(REQUESTER_ID);
        when(userService.grantRolesToUser(userId, roleIds, REQUESTER_ID)).thenReturn(updatedUser);

        ResponseEntity<User> response = usersController.grantRolesToUser(userId, roleIds, "Bearer token", requester);

        assertEquals(HttpStatus.OK, response.getStatusCode());
        assertEquals(updatedUser, response.getBody());
    }

    @Test
    void revokeRolesFromUser_shouldReturnUpdatedUser() {
        Long userId = 1L;
        List<Long> roleIds = List.of(2L, 3L);
        User updatedUser = buildMockUser();

        when(requester.getUserId()).thenReturn(REQUESTER_ID);
        when(userService.revokeRolesFromUser(userId, roleIds, REQUESTER_ID)).thenReturn(updatedUser);

        ResponseEntity<User> response = usersController.revokeRolesFromUser(userId, roleIds, "Bearer token", requester);

        assertEquals(HttpStatus.OK, response.getStatusCode());
        assertEquals(updatedUser, response.getBody());
    }
}