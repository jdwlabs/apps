package com.jdw.usersrole.services;

import com.jdw.usersrole.exceptions.TooManyAttemptsException;
import io.micrometer.core.instrument.simple.SimpleMeterRegistry;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.ValueSource;

import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.Executors;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicLong;
import java.util.function.Supplier;

import static org.junit.jupiter.api.Assertions.assertDoesNotThrow;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;

@Tag("fast")
@Tag("unit")
class PasswordAttemptLimiterTests {
    private static final String ADDRESS = "someone@jdw.com";

    // Starts near the overflow point, where comparing clock readings directly would fail.
    private final AtomicLong nanos = new AtomicLong(Long.MAX_VALUE - Duration.ofMinutes(1).toNanos());
    private final SimpleMeterRegistry registry = new SimpleMeterRegistry();

    private PasswordAttemptLimiter limiter(String mode, int burst) {
        return new PasswordAttemptLimiter(mode, registry, nanos::get, 1, burst);
    }

    private PasswordAttemptLimiter enforcing() {
        return limiter("enforce", 1_000_000);
    }

    private void pass(Duration duration) {
        nanos.addAndGet(duration.toNanos());
    }

    private static void wrong(Supplier<PasswordAttemptLimiter.Attempt> admit) {
        try (var attempt = admit.get()) {
            attempt.wrong();
        }
    }

    private static void right(Supplier<PasswordAttemptLimiter.Attempt> admit) {
        try (var attempt = admit.get()) {
            attempt.right();
        }
    }

    private static int refusedFor(Supplier<PasswordAttemptLimiter.Attempt> admit) {
        return assertThrows(TooManyAttemptsException.class, admit::get).getRetryAfterSeconds();
    }

    private double refusals(String surface, String reason, String mode) {
        return registry.get("sign.in.refusals")
                .tags("surface", surface, "reason", reason, "mode", mode)
                .counter()
                .count();
    }

    @Test
    void theWaitGrowsFromThirtySecondsToFiveMinutes() {
        var limiter = enforcing();
        for (int i = 0; i < PasswordAttemptLimiter.FREE_FAILURES; i++) {
            wrong(() -> limiter.signIn(ADDRESS));
        }
        for (int wait : new int[]{30, 60, 120, 240, 300, 300}) {
            assertEquals(wait, refusedFor(() -> limiter.signIn(ADDRESS)));
            pass(Duration.ofSeconds(wait).minusMillis(1));
            // Being refused does not push the wait back.
            assertEquals(1, refusedFor(() -> limiter.signIn(ADDRESS)));
            pass(Duration.ofMillis(1));
            wrong(() -> limiter.signIn(ADDRESS));
        }
    }

    @Test
    void theRightPasswordWaitsTooAndThenClearsTheCount() {
        var limiter = enforcing();
        for (int i = 0; i < 5; i++) {
            wrong(() -> limiter.signIn(ADDRESS));
        }
        refusedFor(() -> limiter.signIn(ADDRESS));
        pass(Duration.ofSeconds(30));
        right(() -> limiter.signIn(ADDRESS));

        assertEquals(0, limiter.tracked());
        for (int i = 0; i < 5; i++) {
            wrong(() -> limiter.signIn(ADDRESS));
        }
    }

    @Test
    void failuresAreForgottenAfterThirtyQuietMinutes() {
        var limiter = enforcing();
        for (int i = 0; i < 5; i++) {
            wrong(() -> limiter.signIn(ADDRESS));
        }
        pass(PasswordAttemptLimiter.FORGET_AFTER);
        for (int i = 0; i < 5; i++) {
            wrong(() -> limiter.signIn(ADDRESS));
        }
        assertEquals(30, refusedFor(() -> limiter.signIn(ADDRESS)));
    }

    @Test
    void anotherLetterCaseCannotClearTheCountAndTheSurfacesAreSeparate() {
        var limiter = enforcing();
        for (int i = 0; i < 4; i++) {
            wrong(() -> limiter.signIn(ADDRESS));
        }
        // Accounts differ by letter case, so this may be someone else's to sign in to.
        right(() -> limiter.signIn("SomeOne@JDW.com"));
        wrong(() -> limiter.signIn(ADDRESS));
        refusedFor(() -> limiter.signIn(ADDRESS));
        right(() -> limiter.currentPassword(1));
        for (int i = 0; i < 5; i++) {
            wrong(() -> limiter.currentPassword(2));
        }
        refusedFor(() -> limiter.currentPassword(2));
        right(() -> limiter.signIn("another@jdw.com"));
    }

    @Test
    void aCheckThatNeverFinishedCountsNothing() {
        var limiter = enforcing();
        for (int i = 0; i < 50; i++) {
            limiter.signIn(ADDRESS).close();
        }
        assertEquals(0, limiter.tracked());
    }

    @ParameterizedTest
    @ValueSource(ints = {0, 3, 5})
    void parallelGuessesCannotPassTheThreshold(int alreadyFailed) throws InterruptedException {
        var limiter = enforcing();
        for (int i = 0; i < alreadyFailed; i++) {
            wrong(() -> limiter.signIn(ADDRESS));
        }
        pass(Duration.ofSeconds(30));
        var admitted = new AtomicInteger();
        var held = new CountDownLatch(1);
        var decided = new CountDownLatch(50);
        try (var pool = Executors.newFixedThreadPool(50)) {
            for (int i = 0; i < 50; i++) {
                pool.execute(() -> {
                    try (var attempt = limiter.signIn(ADDRESS)) {
                        admitted.incrementAndGet();
                        decided.countDown();
                        held.await();
                        attempt.wrong();
                    } catch (TooManyAttemptsException e) {
                        decided.countDown();
                    } catch (InterruptedException e) {
                        Thread.currentThread().interrupt();
                    }
                });
            }
            decided.await();
            held.countDown();
        }
        assertEquals(Math.max(5 - alreadyFailed, 1), admitted.get());
    }

    @Test
    void theReplicaChecksOnlySoManyPasswords() {
        var limiter = limiter("enforce", 3);
        for (int i = 0; i < 3; i++) {
            var address = "a" + i + "@jdw.com";
            wrong(() -> limiter.signIn(address));
        }
        assertEquals(1, refusedFor(() -> limiter.signIn(ADDRESS)));
        refusedFor(() -> limiter.currentPassword(1));
        pass(Duration.ofSeconds(1));
        right(() -> limiter.signIn(ADDRESS));
        assertEquals(1, refusals("sign_in", "busy", "enforce"));
        assertEquals(1, refusals("current_password", "busy", "enforce"));
    }

    @Test
    void fillingTheTableDoesNotFreeAGuardedAccount() {
        var limiter = enforcing();
        for (int i = 0; i < 5; i++) {
            wrong(() -> limiter.signIn(ADDRESS));
        }
        // One short of guarded, and older than everything that follows.
        for (int i = 0; i < 4; i++) {
            wrong(() -> limiter.signIn("nearly@jdw.com"));
        }
        pass(Duration.ofSeconds(1));
        for (int i = 0; i < PasswordAttemptLimiter.MAX_TRACKED_ACCOUNTS + 500; i++) {
            var address = "filler" + i + "@jdw.com";
            wrong(() -> limiter.signIn(address));
        }

        assertEquals(PasswordAttemptLimiter.MAX_TRACKED_ACCOUNTS, limiter.tracked());
        assertEquals(29, refusedFor(() -> limiter.signIn(ADDRESS)));
        wrong(() -> limiter.signIn("nearly@jdw.com"));
        refusedFor(() -> limiter.signIn("nearly@jdw.com"));
    }

    @ParameterizedTest
    @ValueSource(strings = {"report", "", "ENFORCE", "enforced"})
    void reportingRefusesNobodyAndCountsWhatItWouldHaveRefused(String mode) {
        var limiter = limiter(mode, 7);
        for (int i = 0; i < 7; i++) {
            assertDoesNotThrow(() -> wrong(() -> limiter.signIn(ADDRESS)));
        }
        assertEquals(5, refusals("sign_in", "wrong_password", "report"));
        assertEquals(2, refusals("sign_in", "waiting", "report"));
        // The two that would have been refused used none of the replica's allowance.
        right(() -> limiter.signIn("b@jdw.com"));
        right(() -> limiter.signIn("c@jdw.com"));
        assertDoesNotThrow(() -> right(() -> limiter.signIn("d@jdw.com")));
        assertEquals(1, refusals("sign_in", "busy", "report"));
        right(() -> limiter.signIn(ADDRESS));
        assertEquals(0, limiter.tracked());
    }

    @Test
    void offDoesNothing() {
        var limiter = limiter("off", 1);
        for (int i = 0; i < 20; i++) {
            wrong(() -> limiter.signIn(ADDRESS));
        }
        assertEquals(0, limiter.tracked());
        assertEquals(0, refusals("sign_in", "wrong_password", "off"));
    }

    @Test
    void everyRefusalSeriesStartsAtZeroAndCarriesNoIdentity() {
        enforcing();
        var series = new ArrayList<String>();
        registry.getMeters().forEach(meter -> {
            assertEquals(List.of("mode", "reason", "surface"),
                    meter.getId().getTags().stream().map(tag -> tag.getKey()).toList());
            series.add(meter.getId().getName());
        });
        assertEquals(6, series.size());
    }
}
