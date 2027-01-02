package com.jdw.usersrole.services;

import com.jdw.usersrole.dtos.RoleRequestDTO;
import com.jdw.usersrole.exceptions.ResourceExistsException;
import com.jdw.usersrole.exceptions.ResourceNotFoundException;
import com.jdw.usersrole.metrics.ExecutionTimeLogger;
import com.jdw.usersrole.models.Role;
import com.jdw.usersrole.models.Status;
import com.jdw.usersrole.models.UserRole;
import com.jdw.usersrole.repositories.RoleRepository;
import jakarta.validation.Valid;
import jakarta.validation.constraints.NotEmpty;
import jakarta.validation.constraints.NotNull;
import lombok.RequiredArgsConstructor;
import lombok.extern.slf4j.Slf4j;
import org.springframework.stereotype.Service;

import java.sql.Timestamp;
import java.time.Instant;
import java.util.List;

@Service
@RequiredArgsConstructor
@Slf4j
public class RoleService {
    private final RoleRepository roleRepository;
    private final UserService userService;

    @ExecutionTimeLogger
    public List<Role> getAllRoles() {
        log.info("Getting all roles");
        return roleRepository.findAll();
    }

    @ExecutionTimeLogger
    public Role getRoleById(@NotNull Long id) {
        log.info("Getting role with id {}", id);
        return roleRepository.findById(id)
                .orElseThrow(() -> new ResourceNotFoundException("Role not found with id " + id));
    }

    @ExecutionTimeLogger
    public Role getRoleByName(@NotNull String name) {
        log.info("Getting role with name {}", name);
        return roleRepository.findByName(name)
                .orElseThrow(() -> new ResourceNotFoundException("Role not found with name " + name));
    }

    @ExecutionTimeLogger
    public Role createRole(@NotNull @Valid RoleRequestDTO roleDTO, @NotNull Long requesterUserId) {
        log.info("Creating role: role={}, requesterId={}", roleDTO, requesterUserId);
        roleRepository.findByName(roleDTO.name()).ifPresent(role -> {
            throw new ResourceExistsException("Role already exists with name " + roleDTO.name());
        });
        Timestamp currentTime = Timestamp.from(Instant.now());
        Role newRole = Role.builder()
                .id(null)
                .name(roleDTO.name())
                .description(roleDTO.description())
                .status(Status.ACTIVE.name())
                .users(null)
                .createdByUserId(requesterUserId)
                .createdTime(currentTime)
                .modifiedByUserId(requesterUserId)
                .modifiedTime(currentTime)
                .build();
        return roleRepository.save(newRole);
    }

    @ExecutionTimeLogger
    public Role updateRole(@NotNull Long id, @NotNull @Valid RoleRequestDTO roleDTO, @NotNull Long requesterUserId) {
        log.info("Updating role: id={}, role={}, requesterId={}", id, roleDTO, requesterUserId);
        Role currentRole = roleRepository.findById(id)
                .orElseThrow(() -> new ResourceNotFoundException("Role not found with id " + id));
        Timestamp currentTime = Timestamp.from(Instant.now());
        Role updatedRole = Role.builder()
                .id(id)
                .name(roleDTO.name())
                .description(roleDTO.description())
                .status(currentRole.status())
                .users(currentRole.users())
                .createdByUserId(currentRole.createdByUserId())
                .createdTime(currentRole.createdTime())
                .modifiedByUserId(requesterUserId)
                .modifiedTime(currentTime)
                .build();
        return roleRepository.save(updatedRole);
    }

    @ExecutionTimeLogger
    public void deleteRole(@NotNull Long id, @NotNull Long requesterUserId) {
        log.info("Deleting role with: id={}, requesterId={}", id, requesterUserId);
        roleRepository.deleteById(id);
    }

    @ExecutionTimeLogger
    public Role grantUsersToRole(@NotNull Long id, @NotEmpty List<Long> userIds, @NotNull Long requesterUserId) {
        log.info("Granting users to role: id={}, userIds={}, requesterId={}", id, userIds, requesterUserId);
        userService.validateAdminRoleRequest(List.of(id), requesterUserId);
        List<UserRole> userRoleList = buildUserRoleList(id, userIds, requesterUserId);
        return roleRepository.grantUsers(userRoleList);
    }

    @ExecutionTimeLogger
    public Role revokeUsersFromRole(@NotNull Long id, @NotEmpty List<Long> userIds, @NotNull Long requesterUserId) {
        log.info("Revoking users from role: id={}, userIds={}, requesterId={}", id, userIds, requesterUserId);
        userService.validateAdminRoleRequest(List.of(id), requesterUserId);
        List<UserRole> userRoleList = buildUserRoleList(id, userIds, requesterUserId);
        return roleRepository.revokeUsers(userRoleList);
    }

    List<UserRole> buildUserRoleList(Long roleId, List<Long> userIds, Long requesterUserId) {
        roleRepository.findById(roleId)
                .orElseThrow(() -> new ResourceNotFoundException("Role not found with id " + roleId));
        userIds.forEach(userService::getUserById);
        Timestamp currentTime = Timestamp.from(Instant.now());
        return userIds.stream()
                .map(userId -> UserRole.builder()
                        .userId(userId)
                        .roleId(roleId)
                        .createdByUserId(requesterUserId)
                        .createdTime(currentTime)
                        .build())
                .toList();
    }
}
