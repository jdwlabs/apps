package com.jdw.usersrole.dtos;

import com.fasterxml.jackson.annotation.JsonProperty;
import com.jdw.usersrole.validation.MaxUtf8Bytes;
import com.jdw.usersrole.validation.NewPassword;
import jakarta.validation.constraints.Email;
import jakarta.validation.constraints.NotBlank;
import jakarta.validation.constraints.NotNull;
import jakarta.validation.constraints.Pattern;

public record UserRequestDTO(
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
        @MaxUtf8Bytes(value = 72, groups = NewPassword.class, message = "Password must be at most 72 bytes long")
        String password
) {
    // Records generate a canonical toString() that includes every component, so the plain
    // @ToString.Exclude approach does not apply here — this override is the only way to
    // keep the cleartext password out of anything that formats this DTO (e.g. a log call).
    @Override
    public String toString() {
        return "UserRequestDTO[emailAddress=" + emailAddress + ", password=***]";
    }
}
