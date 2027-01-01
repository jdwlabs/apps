package com.jdw.usersrole.services;

import com.jdw.usersrole.exceptions.TooManyAttemptsException;
import io.micrometer.core.instrument.Counter;
import io.micrometer.core.instrument.MeterRegistry;
import io.micrometer.core.instrument.simple.SimpleMeterRegistry;
import lombok.extern.slf4j.Slf4j;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.stereotype.Component;

import java.nio.ByteBuffer;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.time.Duration;
import java.util.HashMap;
import java.util.Iterator;
import java.util.Locale;
import java.util.Map;
import java.util.function.LongSupplier;

// Slows password guessing per account and caps how many passwords one replica
// checks. Kept in step with identity-service, which must answer the same way.
// State is per replica and a restart clears it.
@Component
@Slf4j
public class PasswordAttemptLimiter {
    static final int FREE_FAILURES = 5;
    static final Duration FIRST_WAIT = Duration.ofSeconds(30);
    static final Duration LONGEST_WAIT = Duration.ofSeconds(300);
    static final Duration FORGET_AFTER = Duration.ofMinutes(30);
    static final int MAX_TRACKED_ACCOUNTS = 10_000;
    static final int CHECKS_PER_SECOND = 5;
    static final int CHECK_BURST = 20;
    static final int BUSY_RETRY_SECONDS = 1;

    private static final long NANOS_PER_SECOND = Duration.ofSeconds(1).toNanos();

    enum Mode {OFF, REPORT, ENFORCE}

    private enum Surface {SIGN_IN, CURRENT_PASSWORD}

    private enum Reason {WRONG_PASSWORD, WAITING, BUSY}

    private static final class Account {
        private int failures;
        private int pending;
        // Set when the account is first tracked and at each failure.
        private long touched;
    }

    private final Mode mode;
    private final LongSupplier nanoTime;
    private final int checksPerSecond;
    private final int checkBurst;
    // Separate tables, so guessing on one surface never delays or evicts the other.
    private final Map<Surface, Map<Object, Account>> accounts = Map.of(
            Surface.SIGN_IN, new HashMap<>(),
            Surface.CURRENT_PASSWORD, new HashMap<>());
    private final Map<Surface, Map<Reason, Counter>> refusals = new HashMap<>();
    private double tokens;
    private long refilled;

    @Autowired
    public PasswordAttemptLimiter(@Value("${app.sign-in-limit.mode}") String mode, MeterRegistry registry) {
        this(mode, registry, System::nanoTime, CHECKS_PER_SECOND, CHECK_BURST);
        log.info("Password attempt limit mode: {}", this.mode);
    }

    PasswordAttemptLimiter(String mode, MeterRegistry registry, LongSupplier nanoTime,
                           int checksPerSecond, int checkBurst) {
        // Anything unrecognised reports only, so a typo can neither refuse anyone nor go unseen.
        this.mode = switch (mode) {
            case "off" -> Mode.OFF;
            case "enforce" -> Mode.ENFORCE;
            default -> Mode.REPORT;
        };
        this.nanoTime = nanoTime;
        this.checksPerSecond = checksPerSecond;
        this.checkBurst = checkBurst;
        this.tokens = checkBurst;
        this.refilled = nanoTime.getAsLong();
        for (Surface surface : Surface.values()) {
            Map<Reason, Counter> counters = new HashMap<>();
            for (Reason reason : Reason.values()) {
                counters.put(reason, Counter.builder("sign.in.refusals")
                        .tag("surface", label(surface))
                        .tag("reason", label(reason))
                        .tag("mode", label(this.mode))
                        .register(registry));
            }
            refusals.put(surface, counters);
        }
    }

    static PasswordAttemptLimiter unlimited() {
        // Not the logging constructor: a stand-in's mode would read as the service's own.
        return new PasswordAttemptLimiter(
                "off", new SimpleMeterRegistry(), System::nanoTime, CHECKS_PER_SECOND, CHECK_BURST);
    }

    Attempt signIn(String emailAddress) {
        // Exactly as sent: accounts differ by letter case, so folding it would let the
        // owner of one variant clear the count of another.
        return admit(Surface.SIGN_IN, digest(emailAddress));
    }

    Attempt currentPassword(long userId) {
        return admit(Surface.CURRENT_PASSWORD, userId);
    }

    synchronized int tracked() {
        return accounts.values().stream().mapToInt(Map::size).sum();
    }

    // Reserves a password check. While enforcing, a refusal is thrown before anything is checked.
    private synchronized Attempt admit(Surface surface, Object key) {
        if (mode == Mode.OFF) {
            return new Attempt(surface, key, null);
        }
        long now = nanoTime.getAsLong();
        Map<Object, Account> table = accounts.get(surface);
        Account account = table.get(key);
        if (account != null) {
            forgetIfStale(account, now);
            int waitSeconds = waitSeconds(account, now);
            if (waitSeconds > 0) {
                return refuse(surface, key, Reason.WAITING, waitSeconds);
            }
        }
        if (!takeToken(now)) {
            return refuse(surface, key, Reason.BUSY, BUSY_RETRY_SECONDS);
        }
        if (account == null) {
            if (table.size() >= MAX_TRACKED_ACCOUNTS) {
                evictLeastGuarded(table, now);
            }
            account = new Account();
            account.touched = now;
            table.put(key, account);
        }
        // Counted from here, so a burst of parallel guesses cannot all pass the threshold.
        account.pending++;
        return new Attempt(surface, key, account);
    }

    private Attempt refuse(Surface surface, Object key, Reason reason, int retryAfterSeconds) {
        refusals.get(surface).get(reason).increment();
        if (mode == Mode.ENFORCE) {
            throw new TooManyAttemptsException(retryAfterSeconds);
        }
        // Reporting lets the check run but leaves it uncounted, as it would not have happened.
        return new Attempt(surface, key, null);
    }

    // Zero when the account may try now.
    private static int waitSeconds(Account account, long now) {
        int counted = account.failures + account.pending;
        if (counted < FREE_FAILURES) {
            return 0;
        }
        long remaining = account.failures < FREE_FAILURES
                ? 0
                : waitAfter(account.failures).toNanos() - (now - account.touched);
        if (remaining > 0) {
            return (int) Math.ceilDiv(remaining, NANOS_PER_SECOND);
        }
        if (account.failures >= FREE_FAILURES && account.pending == 0) {
            return 0;
        }
        // Another check is in flight; assume it fails.
        return (int) waitAfter(counted).toSeconds();
    }

    private static Duration waitAfter(int failures) {
        int doublings = Math.min(Math.max(failures - FREE_FAILURES, 0), 10);
        Duration wait = FIRST_WAIT.multipliedBy(1L << doublings);
        return wait.compareTo(LONGEST_WAIT) < 0 ? wait : LONGEST_WAIT;
    }

    private static void forgetIfStale(Account account, long now) {
        if (now - account.touched >= FORGET_AFTER.toNanos()) {
            account.failures = 0;
        }
    }

    // Fewest failures first, then oldest. Dropping simply the oldest would let anyone
    // free a guarded account by naming enough other addresses.
    private static void evictLeastGuarded(Map<Object, Account> table, long now) {
        Iterator<Map.Entry<Object, Account>> entries = table.entrySet().iterator();
        Map.Entry<Object, Account> victim = entries.next();
        forgetIfStale(victim.getValue(), now);
        while (entries.hasNext()) {
            Map.Entry<Object, Account> entry = entries.next();
            Account candidate = entry.getValue();
            forgetIfStale(candidate, now);
            int weight = candidate.failures + candidate.pending;
            int lowest = victim.getValue().failures + victim.getValue().pending;
            if (weight < lowest || (weight == lowest && candidate.touched - victim.getValue().touched < 0)) {
                victim = entry;
            }
        }
        table.remove(victim.getKey());
    }

    private boolean takeToken(long now) {
        double earned = (double) (now - refilled) / NANOS_PER_SECOND * checksPerSecond;
        tokens = Math.min(checkBurst, tokens + earned);
        refilled = now;
        if (tokens < 1) {
            return false;
        }
        tokens--;
        return true;
    }

    private static ByteBuffer digest(String value) {
        // A fixed-size key bounds memory whatever a caller sends, and keeps no address.
        try {
            return ByteBuffer.wrap(MessageDigest.getInstance("SHA-256")
                    .digest(value.getBytes(StandardCharsets.UTF_8)));
        } catch (NoSuchAlgorithmException e) {
            throw new IllegalStateException(e);
        }
    }

    private static String label(Enum<?> value) {
        return value.name().toLowerCase(Locale.ROOT);
    }

    // One admitted password check. Closing it unsettled, as after a storage failure,
    // counts nothing.
    final class Attempt implements AutoCloseable {
        private final Surface surface;
        private final Object key;
        private Account reserved;

        private Attempt(Surface surface, Object key, Account reserved) {
            this.surface = surface;
            this.key = key;
            this.reserved = reserved;
        }

        void wrong() {
            synchronized (PasswordAttemptLimiter.this) {
                if (reserved == null) {
                    return;
                }
                long now = nanoTime.getAsLong();
                forgetIfStale(reserved, now);
                reserved.pending--;
                reserved.failures++;
                reserved.touched = now;
                reserved = null;
                refusals.get(surface).get(Reason.WRONG_PASSWORD).increment();
            }
        }

        void right() {
            synchronized (PasswordAttemptLimiter.this) {
                Account account = accounts.get(surface).get(key);
                if (account != null) {
                    account.failures = 0;
                }
                close();
                if (account != null && account.pending == 0) {
                    accounts.get(surface).remove(key);
                }
            }
        }

        @Override
        public void close() {
            synchronized (PasswordAttemptLimiter.this) {
                if (reserved == null) {
                    return;
                }
                reserved.pending--;
                if (reserved.pending == 0 && reserved.failures == 0) {
                    accounts.get(surface).remove(key, reserved);
                }
                reserved = null;
            }
        }
    }
}
