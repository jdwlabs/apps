package com.jdw.usersrole.dtos;

import com.fasterxml.jackson.annotation.JsonProperty;
import com.jdw.usersrole.validation.MaxUtf8Bytes;
import jakarta.validation.constraints.Email;
import jakarta.validation.constraints.NotBlank;
import jakarta.validation.constraints.NotNull;
import jakarta.validation.constraints.Pattern;

public record UserUpdateRequestDTO(
        @NotNull(message = "emailAddress is mandatory")
        @NotBlank(message = "emailAddress is mandatory")
        @Email(message = "emailAddress is not valid", regexp = "^[\\w\\.-]+@[\\w\\.-]+\\.[a-zA-Z]{2,}$")
        String emailAddress,
        @JsonProperty(access = JsonProperty.Access.WRITE_ONLY)
        @NotNull(message = "password is mandatory")
        @NotBlank(message = "password is mandatory")
        @Pattern(
                regexp = "^(?=.*[A-Z])(?=.*[a-z])(?=.*\\d)(?=.*[!@#$%^&*()_+\\-=\\[\\]{};':\"\\\\|,.<>\\/?~`])[A-Za-z\\d!@#$%^&*()_+\\-=\\[\\]{};':\"\\\\|,.<>\\/?~`]{8,}$",
                message = "Password must be at least 8 characters long, contain at least one uppercase letter, one lowercase letter, one number, and one special character. Special characters include: ! @ # $ % ^ & * ( ) _ + - = [ ] { } ; ' : \" \\ | , . < > / ? ~ `"
        )
        @MaxUtf8Bytes(value = 72, message = "Password must be at most 72 bytes long")
        String password,
        // The caller's own, also when updating somebody else. No password policy: a stored
        // password may predate today's rules and must still be provable.
        @JsonProperty(access = JsonProperty.Access.WRITE_ONLY)
        @NotNull(message = "currentPassword is mandatory")
        @NotBlank(message = "currentPassword is mandatory")
        String currentPassword
) {
    // Overrides the generated record toString, which would print both passwords.
    @Override
    public String toString() {
        return "UserUpdateRequestDTO[emailAddress=" + emailAddress + ", password=***, currentPassword=***]";
    }
}
