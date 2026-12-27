package com.jdw.usersrole.exceptions;

public class IncorrectCurrentPasswordException extends RuntimeException {
    public IncorrectCurrentPasswordException() {
        super("current password is incorrect");
    }
}
