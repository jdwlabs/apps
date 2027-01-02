package com.jdw.usersrole.services;

import com.jdw.usersrole.models.SecurityUser;
import io.jsonwebtoken.JwtException;
import io.jsonwebtoken.Jwts;
import io.jsonwebtoken.security.Keys;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.ExtendWith;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.Arguments;
import org.junit.jupiter.params.provider.CsvSource;
import org.junit.jupiter.params.provider.MethodSource;
import org.junit.jupiter.params.provider.ValueSource;
import org.springframework.boot.test.context.runner.ApplicationContextRunner;
import org.springframework.boot.test.system.CapturedOutput;
import org.springframework.boot.test.system.OutputCaptureExtension;
import org.springframework.test.util.ReflectionTestUtils;

import javax.crypto.Mac;
import javax.crypto.SecretKey;
import java.nio.charset.StandardCharsets;
import java.security.GeneralSecurityException;
import java.util.Arrays;
import java.util.Base64;
import java.util.Date;
import java.util.stream.Stream;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;
import static org.junit.jupiter.api.Assertions.assertDoesNotThrow;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.mockito.Mockito.mock;
import static org.mockito.Mockito.when;

@Tag("fast")
@Tag("unit")
@ExtendWith(OutputCaptureExtension.class)
class JwtKeyRotationTests {
    private static final String UNKEYED = "bXl0dGVzdHNlY3JldGtleWZvcmpzb253d2VidG9rZW4xMjM0NTY3ODkwIC1uCg==";
    private static final String OLD = secretOf(48);
    private static final String NEW = secretOf(64);
    private static final String SHORT = secretOf(31);
    private static final String ISSUER_ORIGIN = "http://localhost:8080";

    /**
     * Minted by the Go test minter under {@link #UNKEYED} with kid parity-1.
     * Refresh it with TestPrintGoMintedKeyedToken in the shared auth library.
     */
    private static final String GO_MINTED_KEYED_TOKEN = "eyJhbGciOiJIUzI1NiIsImtpZCI6InBhcml0eS0xIn0.eyJhdWQiOiJodHRwOi8vbG9jYWxob3N0OjgwODAiLCJleHAiOjMzMTI0ODk2MDAsImlhdCI6MTczNTY4OTYwMCwiaXNzIjoiaHR0cDovL2xvY2FsaG9zdDo4MDgwL2F1dGgvYXV0aGVudGljYXRlIiwianRpIjoiNmEyZjFjMzQtOWI3ZS00ZDUxLThmMGEtMmM2ZDVlNGIzYTE5IiwibmJmIjoxNzM1Njg5NjAwLCJwcm9maWxlX2lkIjo3LCJyb2xlcyI6WyJBRE1JTiJdLCJzdWIiOiJwYXJpdHlAamR3LmNvbSIsInVzZXJfaWQiOjQyfQ.MSXsPx9HoqUwo99sMPPYmYhN2pnOv68Qq2QHBTRI16M"; // gitleaks:allow

    /** The same byte pattern the Go suite's parityBandKey writes. */
    private static String secretOf(int length) {
        byte[] key = new byte[length];
        for (int i = 0; i < length; i++) {
            key[i] = (byte) (i * 7 + length);
        }
        return Base64.getEncoder().encodeToString(key);
    }

    private static String entry(String id, String secret) {
        return "{\"kid\":\"" + id + "\",\"secret\":\"" + secret + "\"}";
    }

    private static String keys(String... entries) {
        return "[" + String.join(",", entries) + "]";
    }

    private static JwtService service(String unkeyed, String keySet, String signingKeyId) {
        JwtService service = new JwtService();
        ReflectionTestUtils.setField(service, "jwtExpirationTimeMs", "7200000");
        ReflectionTestUtils.setField(service, "secretKey", unkeyed);
        ReflectionTestUtils.setField(service, "keySet", keySet);
        ReflectionTestUtils.setField(service, "signingKeyId", signingKeyId);
        service.loadKeys();
        return service;
    }

    private static String mint(JwtService service) {
        SecurityUser user = mock(SecurityUser.class);
        when(user.getUsername()).thenReturn("parity@jdw.com");
        return service.generateToken(user, ISSUER_ORIGIN);
    }

    private static SecretKey key(String secret) {
        return Keys.hmacShaKeyFor(Base64.getDecoder().decode(secret));
    }

    private static String header(String token) {
        return new String(Base64.getUrlDecoder().decode(token.split("\\.")[0]), StandardCharsets.UTF_8);
    }

    private static String withHeader(String json) {
        String[] parts = mint(service(UNKEYED, "", "")).split("\\.");
        parts[0] = Base64.getUrlEncoder().withoutPadding().encodeToString(json.getBytes(StandardCharsets.UTF_8));
        return String.join(".", parts);
    }

    /** A token whose signature is good for the header exactly as written. */
    private static String signedWithHeader(String json, String secret) {
        String signed = withHeader(json);
        signed = signed.substring(0, signed.lastIndexOf('.'));
        try {
            Mac mac = Mac.getInstance(key(secret).getAlgorithm());
            mac.init(key(secret));
            return signed + "." + Base64.getUrlEncoder().withoutPadding()
                    .encodeToString(mac.doFinal(signed.getBytes(StandardCharsets.US_ASCII)));
        } catch (GeneralSecurityException e) {
            throw new IllegalStateException(e);
        }
    }

    private static Arguments kidNamingNoKey(String name, String kidJson) {
        return Arguments.of(name, UNKEYED, "",
                signedWithHeader("{\"alg\":\"HS256\",\"kid\":" + kidJson + "}", UNKEYED));
    }

    @ParameterizedTest(name = "{0}")
    @CsvSource(delimiter = '|', value = {
            "UNKEYED | false | false | unnamed key only | unnamed key",
            "UNKEYED | true  | false | unnamed key, a, b | unnamed key",
            "UNKEYED | true  | true  | unnamed key, a, b | b",
            "NONE    | true  | true  | a, b | b",
            "NONE    | false | false | no key | no key"})
    void boot_shouldLogTheKeyIdsAndNothingElse(String unkeyed, boolean named, boolean signsNamed,
                                               String accepted, String signsWith, CapturedOutput output) {
        service(unkeyed.equals("NONE") ? "" : UNKEYED,
                named ? keys(entry("b", NEW), entry("a", OLD)) : "", signsNamed ? "b" : "");

        assertThat(output).contains("jwt keys: accepts " + accepted + "; signs with " + signsWith)
                .doesNotContain(UNKEYED.substring(0, 8), NEW.substring(0, 8), OLD.substring(0, 8));
    }

    @ParameterizedTest(name = "[{0}]")
    @ValueSource(strings = {"   ", "dG9vLXNob3J0", "!!!not-base64!!!"})
    void boot_shouldNotClaimAKeyItCannotUse(String secret, CapturedOutput output) {
        // The capture also holds what the class logged while it was being set up.
        int before = output.getAll().length();

        service(secret, "", "");

        String logged = output.getAll().substring(before);
        assertThat(logged).contains("jwt keys: accepts no key; signs with no key")
                .contains("UR_JWT_SECRET_KEY is not base64 of at least 32 bytes")
                .doesNotContain("unnamed key");
        if (!secret.isBlank()) {
            assertThat(logged).doesNotContain(secret);
        }
    }

    @ParameterizedTest(name = "{0}")
    @MethodSource("sharedSecrets")
    void boot_shouldRefuseOneSecretUnderTwoNames(String names, String unkeyed, String keySet) {
        assertThatThrownBy(() -> service(unkeyed, keySet, "a"))
                .isInstanceOf(IllegalStateException.class)
                .hasMessageContaining(names)
                .hasMessageNotContaining(NEW.substring(0, 8));
    }

    private static Stream<Arguments> sharedSecrets() {
        return Stream.of(
                Arguments.of("kid a holds the same secret as the unnamed key", NEW, keys(entry("a", NEW))),
                Arguments.of("kids a and b hold the same secret", UNKEYED, keys(entry("a", NEW), entry("b", NEW))));
    }

    @Test
    void generateToken_shouldWriteNoKidUntilASigningKeyIsNamed() {
        assertEquals("{\"alg\":\"HS256\"}", header(mint(service(UNKEYED, "", ""))));
        assertEquals("{\"alg\":\"HS256\"}", header(mint(service(UNKEYED, keys(entry("new", NEW)), ""))));
    }

    @Test
    void generateToken_shouldReadABlankSigningKeyIdAsUnset() {
        assertEquals("{\"alg\":\"HS256\"}", header(mint(service(UNKEYED, "", " \n"))));
    }

    @Test
    void generateToken_shouldStampTheSigningKeyIdAndUseItsAlgorithm() {
        String token = mint(service(UNKEYED, keys(entry("new", NEW)), "new\n"));

        assertThat(header(token)).contains("\"kid\":\"new\"", "\"alg\":\"HS512\"");
        assertDoesNotThrow(() -> Jwts.parser().verifyWith(key(NEW)).build().parseSignedClaims(token));
    }

    @Test
    void extractAllClaims_shouldAcceptEveryConfiguredKeyDuringAnOverlap() {
        JwtService verifier = service(UNKEYED, keys(entry("old", OLD), entry("new", NEW)), "new");

        for (String token : new String[]{
                mint(service(UNKEYED, "", "")),
                mint(service(UNKEYED, keys(entry("old", OLD)), "old")),
                mint(verifier)}) {
            assertEquals("parity@jdw.com", verifier.extractEmailAddress(token));
        }
    }

    @Test
    void extractAllClaims_shouldAcceptAKeyedTokenTheGoMinterSigned() {
        JwtService verifier = service("", keys(entry("parity-1", UNKEYED)), "parity-1");

        assertEquals("parity@jdw.com", verifier.extractEmailAddress(GO_MINTED_KEYED_TOKEN));
    }

    @Test
    void generateToken_keyedFixtureForTheGoSide() {
        String token = mint(service("", keys(entry("parity-1", UNKEYED)), "parity-1"));

        System.out.println("parity_test keyed JVM token: " + token);
        assertThat(header(token)).contains("\"kid\":\"parity-1\"");
    }

    @Test
    void extractAllClaims_shouldReadANullKidAsAnAbsentOne() throws Exception {
        String token = signedWithHeader("{\"alg\":\"HS256\",\"kid\":null}", UNKEYED);

        assertEquals("parity@jdw.com", service(UNKEYED, "", "").extractEmailAddress(token));
    }

    private static Stream<Arguments> refusedTokens() {
        String current = keys(entry("new", NEW));
        String both = keys(entry("old", OLD), entry("new", NEW));
        return Stream.of(
                Arguments.of("unknown kid", UNKEYED, both,
                        Jwts.builder().header().keyId("nope").and().subject("a").signWith(key(NEW)).compact()),
                Arguments.of("unknown kid under the unkeyed secret", UNKEYED, "",
                        Jwts.builder().header().keyId("nope").and().subject("a").signWith(key(UNKEYED)).compact()),
                kidNamingNoKey("empty kid", "\"\""),
                kidNamingNoKey("blank kid", "\"  \""),
                kidNamingNoKey("tab kid", "\"\\t\""),
                kidNamingNoKey("empty array kid", "[]"),
                kidNamingNoKey("empty object kid", "{}"),
                kidNamingNoKey("numeric kid", "1"),
                Arguments.of("padded kid", UNKEYED, both,
                        signedWithHeader("{\"alg\":\"HS384\",\"kid\":\" old\"}", OLD)),
                Arguments.of("no kid and no unkeyed secret", "", current,
                        Jwts.builder().subject("a").signWith(key(NEW)).compact()),
                Arguments.of("keyed secret without its kid", UNKEYED, both,
                        Jwts.builder().subject("a").signWith(key(NEW)).compact()),
                Arguments.of("retired keyed secret", UNKEYED, current,
                        Jwts.builder().header().keyId("old").and().subject("a").signWith(key(OLD)).compact()),
                Arguments.of("retired unkeyed secret", "", current,
                        Jwts.builder().subject("a").signWith(key(UNKEYED)).compact()),
                Arguments.of("another key's algorithm", UNKEYED, both,
                        Jwts.builder().header().keyId("new").and().subject("a").signWith(key(OLD)).compact()),
                Arguments.of("shorter algorithm than the key derives", UNKEYED, both,
                        Jwts.builder().header().keyId("new").and().subject("a")
                                .signWith(key(NEW), Jwts.SIG.HS256).compact()),
                Arguments.of("none with a known kid", UNKEYED, both,
                        Jwts.builder().header().keyId("new").and().subject("a").compact()),
                Arguments.of("none without a kid", UNKEYED, "",
                        Jwts.builder().subject("a").expiration(new Date(System.currentTimeMillis() + 60000)).compact()));
    }

    @ParameterizedTest(name = "{0}")
    @MethodSource("refusedTokens")
    void extractAllClaims_shouldRefuse(String name, String unkeyed, String keySet, String token) {
        JwtService verifier = service(unkeyed, keySet, keySet.isEmpty() ? "" : "new");

        assertThrows(JwtException.class, () -> verifier.extractAllClaims(token), name);
    }

    private static Stream<Arguments> unusableConfigurations() {
        return Stream.of(
                Arguments.of("not json", UNKEYED, NEW, ""),
                Arguments.of("not an array", UNKEYED, entry("a", NEW), ""),
                Arguments.of("empty array", UNKEYED, "[]", ""),
                Arguments.of("trailing data", UNKEYED, keys(entry("a", NEW)) + "[]", ""),
                Arguments.of("non-object entry", UNKEYED, "[\"" + NEW + "\"]", ""),
                Arguments.of("non-string value", UNKEYED, "[{\"kid\":1,\"secret\":\"" + NEW + "\"}]", ""),
                Arguments.of("unknown field", UNKEYED,
                        "[{\"kid\":\"a\",\"secret\":\"" + NEW + "\",\"alg\":\"HS512\"}]", ""),
                Arguments.of("repeated field", UNKEYED,
                        "[{\"kid\":\"a\",\"secret\":\"" + NEW + "\",\"secret\":\"" + NEW + "\"}]", ""),
                Arguments.of("empty kid", UNKEYED, keys(entry("", NEW)), ""),
                Arguments.of("secret as kid", UNKEYED, keys(entry(secretOf(32), NEW)), ""),
                Arguments.of("duplicate kid", UNKEYED, keys(entry("a", NEW), entry("a", OLD)), ""),
                Arguments.of("empty secret", UNKEYED, keys(entry("a", "")), ""),
                Arguments.of("short secret", UNKEYED, keys(entry("a", SHORT)), ""),
                Arguments.of("not base64", UNKEYED, keys(entry("a", "!" + NEW)), ""),
                Arguments.of("signing id naming no key", UNKEYED, keys(entry("a", NEW)), "b"),
                Arguments.of("signing id without a key set", UNKEYED, "", "a"),
                Arguments.of("nothing to mint with", "", keys(entry("a", NEW)), ""),
                Arguments.of("unusable unkeyed secret beside a key set", SHORT, keys(entry("a", NEW)), "a"));
    }

    @ParameterizedTest(name = "{0}")
    @MethodSource("unusableConfigurations")
    void boot_shouldFailWithoutQuotingTheConfiguration(String name, String unkeyed, String keySet, String signingId) {
        new ApplicationContextRunner()
                .withBean(JwtService.class)
                .withPropertyValues(
                        "app.jwt.expiration-time-ms=7200000",
                        "app.jwt.secret-key=" + unkeyed,
                        "app.jwt.key-set=" + keySet,
                        "app.jwt.signing-key-id=" + signingId)
                .run(context -> {
                    assertThat(context).as(name).hasFailed();
                    Throwable failure = context.getStartupFailure();
                    String chain = Stream.iterate(failure, t -> t != null, Throwable::getCause)
                            .map(Throwable::toString)
                            .reduce("", String::concat);
                    assertThat(chain).contains("UR_JWT_");
                    for (String secret : Arrays.asList(NEW, OLD, SHORT)) {
                        assertThat(chain).doesNotContain(secret.substring(0, 8));
                    }
                });
    }

    @Test
    void boot_shouldSucceedWithNothingConfiguredBeyondTheUnkeyedSecret() {
        new ApplicationContextRunner()
                .withBean(JwtService.class)
                .withPropertyValues("app.jwt.expiration-time-ms=7200000", "app.jwt.secret-key=" + UNKEYED)
                .run(context -> {
                    assertThat(context).hasNotFailed();
                    assertNull(context.getStartupFailure());
                });
    }
}
