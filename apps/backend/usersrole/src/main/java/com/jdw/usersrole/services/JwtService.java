package com.jdw.usersrole.services;

import com.jdw.usersrole.metrics.ExecutionTimeLogger;
import com.jdw.usersrole.models.SecurityUser;
import io.jsonwebtoken.Claims;
import io.jsonwebtoken.Header;
import io.jsonwebtoken.JwtException;
import io.jsonwebtoken.Jwts;
import io.jsonwebtoken.UnsupportedJwtException;
import io.jsonwebtoken.io.Decoders;
import io.jsonwebtoken.security.Keys;
import jakarta.annotation.PostConstruct;
import lombok.extern.slf4j.Slf4j;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.security.core.GrantedAuthority;
import org.springframework.security.core.userdetails.UserDetails;
import org.springframework.stereotype.Service;

import javax.crypto.SecretKey;
import java.util.Date;
import java.util.HashMap;
import java.util.Map;
import java.util.UUID;
import java.util.function.Function;
import java.util.stream.Collectors;

@Service
@Slf4j
public class JwtService {
    @Value("${app.jwt.expiration-time-ms}")
    private String jwtExpirationTimeMs;
    @Value("${app.jwt.secret-key}")
    private String secretKey;
    @Value("${app.jwt.key-set:}")
    private String keySet;
    @Value("${app.jwt.signing-key-id:}")
    private String signingKeyId;

    private Map<String, SecretKey> keyedKeys = Map.of();

    /**
     * Fails the boot on unusable key configuration. With neither a key set nor a
     * signing key id there is nothing new to check, and the unkeyed secret is
     * read on first use as before.
     */
    @PostConstruct
    void loadKeys() {
        boolean hasKeySet = keySet != null && !keySet.isBlank();
        String signingId = signingKeyId == null ? "" : signingKeyId.strip();
        // Stored before the early return: a blank id left as configured would
        // read as naming a key that does not exist.
        signingKeyId = signingId;
        if (!hasKeySet && signingId.isEmpty()) {
            return;
        }
        keyedKeys = hasKeySet ? JwtKeySet.parse(keySet) : Map.of();
        if (!signingId.isEmpty() && !keyedKeys.containsKey(signingId)) {
            throw new IllegalStateException("UR_JWT_SIGNING_KEY_ID names no key in UR_JWT_KEYS");
        }
        boolean hasUnkeyed = secretKey != null && !secretKey.isEmpty();
        if (hasUnkeyed) {
            requireUsableUnkeyedSecret();
        } else if (signingId.isEmpty()) {
            throw new IllegalStateException(
                    "UR_JWT_SIGNING_KEY_ID is unset and there is no UR_JWT_SECRET_KEY to fall back to");
        }
    }

    public String getEmailAddress(String authorizationHeader) {
        log.debug("Retrieving email address with: authorizationHeader={}", authorizationHeader);
        return extractEmailAddress(getJwtToken(authorizationHeader));
    }

    public String getJwtToken(String authorizationHeader) {
        log.debug("Retrieving JWT token with: authorizationHeader={}", authorizationHeader);
        return authorizationHeader.substring(7);
    }

    public String extractEmailAddress(String jwtToken) {
        log.debug("Extracting email address with: jwtToken={}", jwtToken);
        return extractClaim(jwtToken, Claims::getSubject);
    }

    public <T> T extractClaim(String jwtToken, Function<Claims, T> claimsResolver) {
        log.debug("Extracting claim with: jwtToken={}", jwtToken);
        return claimsResolver.apply(extractAllClaims(jwtToken));
    }

    public String generateToken(UserDetails userDetails, String issuerUrl) {
        log.info("Generating empty extra claims token with: emailAddress={}", userDetails.getUsername());
        return generateToken(new HashMap<>(), userDetails, issuerUrl);
    }

    @ExecutionTimeLogger
    public String generateToken(Map<String, Object> extraClaims, UserDetails userDetails, String issuerUrl) {
        log.info("Generating token with: emailAddress={}", userDetails.getUsername());
        Date now = new Date();
        Date expiration = new Date(System.currentTimeMillis() + getJwtExpirationTimeMs());
        Map<String, Object> claims = new HashMap<>(extraClaims);
        claims.put("roles", userDetails.getAuthorities().stream()
                .map(GrantedAuthority::getAuthority)
                .collect(Collectors.toList()));
        claims.put("user_id", ((SecurityUser) userDetails).getUserId());
        claims.put("profile_id", ((SecurityUser) userDetails).getProfileId());
        claims.put("aud", issuerUrl);
        claims.put("iss", issuerUrl + "/auth/authenticate");
        claims.put("jti", UUID.randomUUID().toString());
        claims.put("nbf", now);
        var builder = Jwts.builder();
        if (mintsKeyed()) {
            builder.header().keyId(signingKeyId).and();
        }
        return builder
                .claims(claims)
                .subject(userDetails.getUsername())
                .issuedAt(now)
                .expiration(expiration)
                .signWith(getSignInKey())
                .compact();
    }

    public boolean isTokenValid(String jwtToken, UserDetails userDetails) {
        log.debug("Checking token validation with: jwtToken={}", jwtToken);
        return extractEmailAddress(jwtToken).equals(userDetails.getUsername()) && !isTokenExpired(jwtToken);
    }

    public boolean isTokenExpired(String jwtToken) {
        log.debug("Checking token expiration with: jwtToken={}", jwtToken);
        return extractExpiration(jwtToken).before(new Date());
    }

    protected Date extractExpiration(String jwtToken) {
        log.debug("Extracting expiration with: jwtToken={}", jwtToken);
        return extractClaim(jwtToken, Claims::getExpiration);
    }

    protected Claims extractAllClaims(String jwtToken) throws JwtException {
        log.debug("Extracting all claims with: jwtToken={}", jwtToken);
        return Jwts
                .parser()
                .keyLocator(this::verificationKey)
                .build()
                .parseSignedClaims(jwtToken)
                .getPayload();
    }

    protected SecretKey getSignInKey() {
        log.debug("Retrieving sign in key");
        return mintsKeyed() ? keyedKeys.get(signingKeyId) : unkeyedKey();
    }

    private boolean mintsKeyed() {
        return signingKeyId != null && !signingKeyId.isEmpty();
    }

    private SecretKey unkeyedKey() {
        byte[] keyBytes = Decoders.BASE64.decode(secretKey);
        return Keys.hmacShaKeyFor(keyBytes);
    }

    private void requireUsableUnkeyedSecret() {
        try {
            unkeyedKey();
        } catch (RuntimeException e) {
            // No cause: decoder messages quote characters of the secret.
            throw new IllegalStateException("UR_JWT_SECRET_KEY is not base64 of at least 32 bytes");
        }
    }

    /**
     * Resolves the one key a token may be checked against, and the one
     * algorithm that key derives. The header selects among configured keys and
     * is otherwise only compared, never obeyed.
     */
    private SecretKey verificationKey(Header header) {
        SecretKey key;
        if (header.containsKey("kid")) {
            key = header.get("kid") instanceof String id ? keyedKeys.get(id) : null;
        } else {
            key = secretKey == null || secretKey.isEmpty() ? null : unkeyedKey();
        }
        if (key == null) {
            throw new UnsupportedJwtException("No configured key for the token's key id");
        }
        // jjwt names the key "HmacSHA512" where the token header says "HS512".
        if (!("HS" + key.getAlgorithm().substring("HmacSHA".length())).equals(header.getAlgorithm())) {
            throw new UnsupportedJwtException("Token is not signed with the algorithm the key derives");
        }
        return key;
    }

    private long getJwtExpirationTimeMs() {
        try {
            return Long.parseLong(jwtExpirationTimeMs);
        } catch (NumberFormatException e) {
            log.error("Invalid JWT expiration time format: {}, error={}", jwtExpirationTimeMs, e.toString());
            throw e;
        }
    }
}
