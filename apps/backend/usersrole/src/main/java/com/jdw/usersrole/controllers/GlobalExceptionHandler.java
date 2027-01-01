package com.jdw.usersrole.controllers;

import com.jdw.usersrole.exceptions.IconUploadException;
import com.jdw.usersrole.exceptions.IncorrectCurrentPasswordException;
import com.jdw.usersrole.exceptions.ResourceExistsException;
import com.jdw.usersrole.exceptions.ResourceNotFoundException;
import com.jdw.usersrole.exceptions.TooManyAttemptsException;
import lombok.extern.slf4j.Slf4j;
import org.springframework.http.HttpHeaders;
import org.springframework.http.HttpStatus;
import org.springframework.http.MediaType;
import org.springframework.http.ResponseEntity;
import org.springframework.http.converter.HttpMessageNotReadableException;
import org.springframework.validation.FieldError;
import org.springframework.validation.ObjectError;
import org.springframework.web.bind.MethodArgumentNotValidException;
import org.springframework.web.bind.annotation.ControllerAdvice;
import org.springframework.web.bind.annotation.ExceptionHandler;
import org.springframework.web.multipart.MultipartException;
import org.springframework.web.multipart.support.MissingServletRequestPartException;

import java.nio.charset.StandardCharsets;
import java.util.Comparator;
import java.util.HashMap;
import java.util.Map;

@ControllerAdvice
@Slf4j
public class GlobalExceptionHandler {
    private static final MediaType PLAIN_TEXT = new MediaType(MediaType.TEXT_PLAIN, StandardCharsets.UTF_8);

    @ExceptionHandler(MethodArgumentNotValidException.class)
    public ResponseEntity<Map<String, String>> handle(MethodArgumentNotValidException ex) {
        Map<String, String> errors = new HashMap<>();
        // One message per field and violations arrive in no fixed order, so the later put
        // has to be the more basic rule.
        ex.getBindingResult().getAllErrors().stream()
                .sorted(Comparator.comparingInt(GlobalExceptionHandler::precedence))
                .forEach((error) -> {
                    String fieldName = ((FieldError) error).getField();
                    String errorMessage = error.getDefaultMessage();
                    errors.put(fieldName, errorMessage);
                });
        // Not the exception itself: its text carries every rejected value, passwords included.
        log.warn("Request validation failed: {}", errors);
        return ResponseEntity.badRequest().body(errors);
    }

    private static int precedence(ObjectError error) {
        return switch (String.valueOf(error.getCode())) {
            case "NotNull", "NotBlank" -> 2;
            case "MaxUtf8Bytes" -> 1;
            default -> 0;
        };
    }

    // Not logged here: the service has already recorded the refusal.
    @ExceptionHandler(IncorrectCurrentPasswordException.class)
    public ResponseEntity<Map<String, String>> handle(IncorrectCurrentPasswordException ex) {
        return ResponseEntity.badRequest().body(Map.of("currentPassword", ex.getMessage()));
    }

    // No line of its own: the sign-in path already logs each try.
    @ExceptionHandler(TooManyAttemptsException.class)
    public ResponseEntity<Map<String, Integer>> handle(TooManyAttemptsException ex) {
        return ResponseEntity.status(HttpStatus.TOO_MANY_REQUESTS)
                .header(HttpHeaders.RETRY_AFTER, String.valueOf(ex.getRetryAfterSeconds()))
                .contentType(MediaType.APPLICATION_JSON)
                .body(Map.of("retryAfterSeconds", ex.getRetryAfterSeconds()));
    }

    @ExceptionHandler(ResourceNotFoundException.class)
    public ResponseEntity<String> handle(ResourceNotFoundException ex) {
        log.warn(ex.toString());
        return plainText(HttpStatus.NOT_FOUND, ex.getMessage());
    }

    @ExceptionHandler(ResourceExistsException.class)
    public ResponseEntity<String> handle(ResourceExistsException ex) {
        log.warn(ex.toString());
        return plainText(HttpStatus.CONFLICT, ex.getMessage());
    }

    @ExceptionHandler(IconUploadException.class)
    public ResponseEntity<String> handle(IconUploadException ex) {
        log.error(ex.toString());
        return plainText(HttpStatus.INTERNAL_SERVER_ERROR, ex.getMessage());
    }

    @ExceptionHandler(MultipartException.class)
    public ResponseEntity<String> handle(MultipartException ex) {
        log.warn(ex.toString());
        return plainText(HttpStatus.BAD_REQUEST, ex.getMessage());
    }

    @ExceptionHandler(HttpMessageNotReadableException.class)
    public ResponseEntity<String> handle(HttpMessageNotReadableException ex) {
        // Only the type: the parser's message can repeat a value from the body.
        log.warn("Unreadable request body: {}", ex.getMostSpecificCause().getClass().getSimpleName());
        String errorMessage = "Request body is invalid. Please check the format and try again.";
        return plainText(HttpStatus.BAD_REQUEST, errorMessage);
    }

    @ExceptionHandler(MissingServletRequestPartException.class)
    public ResponseEntity<String> handle(MissingServletRequestPartException ex) {
        log.warn(ex.toString());
        return plainText(HttpStatus.BAD_REQUEST, ex.getMessage());
    }

    // The type is set explicitly: a String body otherwise takes its label from the Accept header.
    private static ResponseEntity<String> plainText(HttpStatus status, String body) {
        return ResponseEntity.status(status).contentType(PLAIN_TEXT).body(body);
    }
}
