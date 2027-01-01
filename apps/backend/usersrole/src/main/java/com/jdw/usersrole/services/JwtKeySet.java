package com.jdw.usersrole.services;

import io.jsonwebtoken.security.Keys;
import tools.jackson.core.JacksonException;
import tools.jackson.core.StreamReadFeature;
import tools.jackson.databind.DeserializationFeature;
import tools.jackson.databind.JsonNode;
import tools.jackson.databind.json.JsonMapper;

import javax.crypto.SecretKey;
import java.util.Arrays;
import java.util.Base64;
import java.util.HashMap;
import java.util.Map;
import java.util.Set;
import java.util.regex.Pattern;

/**
 * Reads the keyed secrets, {@code [{"kid":"...","secret":"<base64>"}]}, under
 * the same rules as the Go verifier. Failures never quote the input or chain
 * the parser's exception: any part of it may be a secret.
 */
final class JwtKeySet {
    private static final JsonMapper MAPPER = JsonMapper.builder()
            .enable(StreamReadFeature.STRICT_DUPLICATE_DETECTION)
            .enable(DeserializationFeature.FAIL_ON_TRAILING_TOKENS)
            .build();
    // Shorter than any accepted secret's encoding, so a secret pasted into the
    // id is refused rather than published in token headers.
    private static final Pattern KEY_ID = Pattern.compile("[A-Za-z0-9._-]{1,32}");
    private static final Pattern BASE64 = Pattern.compile("[A-Za-z0-9+/]*={0,2}");
    private static final int MIN_KEY_BYTES = 32;

    private JwtKeySet() {
    }

    static Map<String, SecretKey> parse(String json) {
        JsonNode root;
        try {
            root = MAPPER.readTree(json);
        } catch (JacksonException e) {
            throw unusable("is not valid JSON");
        }
        if (!root.isArray() || root.isEmpty()) {
            throw unusable("is not a non-empty JSON array");
        }
        Map<String, SecretKey> keys = new HashMap<>();
        for (int position = 0; position < root.size(); position++) {
            JsonNode entry = root.get(position);
            String entryName = "entry " + position + " ";
            if (!entry.isObject() || !Set.of("kid", "secret").containsAll(entry.propertyNames())) {
                throw unusable(entryName + "is not an object holding only kid and secret");
            }
            JsonNode id = entry.get("kid");
            if (id == null || !id.isString() || !KEY_ID.matcher(id.stringValue()).matches()) {
                throw unusable(entryName + "has a kid that is not 1 to 32 characters of A-Z, a-z, 0-9, '.', '_' or '-'");
            }
            SecretKey key = secretKey(entry.get("secret"), entryName);
            if (keys.containsKey(id.stringValue())) {
                throw unusable(entryName + "repeats a kid");
            }
            // Under two names, retiring one would leave the secret accepted.
            keys.forEach((otherId, other) -> {
                if (Arrays.equals(other.getEncoded(), key.getEncoded())) {
                    throw unusable("kids " + otherId + " and " + id.stringValue() + " hold the same secret");
                }
            });
            keys.put(id.stringValue(), key);
        }
        return Map.copyOf(keys);
    }

    private static SecretKey secretKey(JsonNode secret, String entryName) {
        if (secret == null || !secret.isString() || !BASE64.matcher(secret.stringValue().strip()).matches()) {
            throw unusable(entryName + "has a secret that is not base64");
        }
        byte[] bytes;
        try {
            bytes = Base64.getDecoder().decode(secret.stringValue().strip());
        } catch (IllegalArgumentException e) {
            throw unusable(entryName + "has a secret that is not base64");
        }
        if (bytes.length < MIN_KEY_BYTES) {
            throw unusable(entryName + "has a secret shorter than " + MIN_KEY_BYTES + " bytes");
        }
        return Keys.hmacShaKeyFor(bytes);
    }

    private static IllegalStateException unusable(String reason) {
        return new IllegalStateException("UR_JWT_KEYS " + reason);
    }
}
