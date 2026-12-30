package com.jdw.usersrole.exceptions;

import lombok.Getter;

@Getter
public class TooManyAttemptsException extends RuntimeException {
    private final int retryAfterSeconds;

    public TooManyAttemptsException(int retryAfterSeconds) {
        // No stack trace: a flood of refusals must stay cheaper than the check it replaces.
        super("too many password attempts", null, false, false);
        this.retryAfterSeconds = retryAfterSeconds;
    }
}
