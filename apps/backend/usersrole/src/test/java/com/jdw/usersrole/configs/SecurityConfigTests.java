package com.jdw.usersrole.configs;

import com.jdw.usersrole.services.JwtUserDetailService;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.ExtendWith;
import org.mockito.InjectMocks;
import org.mockito.Mock;
import org.mockito.junit.jupiter.MockitoExtension;
import org.springframework.mock.web.MockHttpServletRequest;
import org.springframework.security.authentication.AuthenticationManager;
import org.springframework.security.config.annotation.web.builders.HttpSecurity;
import org.springframework.security.crypto.bcrypt.BCryptPasswordEncoder;
import org.springframework.security.web.SecurityFilterChain;
import org.springframework.web.cors.CorsConfiguration;
import org.springframework.web.cors.CorsConfigurationSource;

import java.util.List;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.Mockito.*;

@ExtendWith(MockitoExtension.class)
@Tag("fast")
@Tag("unit")
class SecurityConfigTests {
    @Mock
    private JwtUserDetailService jwtUserDetailService;
    @InjectMocks
    private SecurityConfig securityConfig;

    @Test
    void testPasswordEncoderBean() {
        var passwordEncoder = securityConfig.passwordEncoder();
        assertNotNull(passwordEncoder);
        assertInstanceOf(BCryptPasswordEncoder.class, passwordEncoder);
    }

    @Test
    void testAuthenticationManagerBean() {
        var authenticationManager = securityConfig.authenticationManager();
        assertNotNull(authenticationManager);
        assertInstanceOf(AuthenticationManager.class, authenticationManager);
    }

    @Test
    void testCorsConfigurationSourceBean() {
        var corsConfigurationSource = securityConfig.corsConfigurationSource(List.of("https://*.jdwlabs.com"));
        assertNotNull(corsConfigurationSource);
        assertInstanceOf(CorsConfigurationSource.class, corsConfigurationSource);

        CorsConfiguration corsConfiguration = corsConfigurationSource.getCorsConfiguration(new MockHttpServletRequest());
        assertNotNull(corsConfiguration);
        assertNotNull(corsConfiguration.getAllowedOriginPatterns());
        assertNotNull(corsConfiguration.getAllowedMethods());
        assertNotNull(corsConfiguration.getAllowedHeaders());
        assertTrue(corsConfiguration.getAllowedOriginPatterns().contains("https://*.jdwlabs.com"));
        assertTrue(corsConfiguration.getAllowedMethods().containsAll(List.of("GET", "POST", "PUT", "DELETE", "HEAD", "PATCH", "OPTIONS")));
        assertTrue(corsConfiguration.getAllowedHeaders().containsAll(List.of("Authorization", "Content-Type")));
    }

    @Test
    void configuredLocalhostPatternsMatchOnlyLocalhost() {
        var configuration = securityConfig.corsConfigurationSource(List.of(
                        "https://*.jdwlabs.com", "http://localhost:[*]", "https://localhost:[*]"))
                .getCorsConfiguration(new MockHttpServletRequest());
        assertNotNull(configuration);

        for (String origin : List.of("https://authui.non.jdwlabs.com", "http://localhost",
                "http://localhost:4200", "https://localhost:8443")) {
            assertEquals(origin, configuration.checkOrigin(origin));
        }
        for (String origin : List.of("http://authui.non.jdwlabs.com", "http://localhost.evil.com",
                "http://evil-localhost:4200", "http://localhost:4200.evil.com", "http://127.0.0.1:4200")) {
            assertNull(configuration.checkOrigin(origin), origin);
        }
    }

    @Test
    void testSecurityFilterChainBean() throws Exception {
        HttpSecurity httpSecurity = mock(HttpSecurity.class, RETURNS_DEEP_STUBS);

        SecurityFilterChain securityFilterChain = securityConfig.securityFilterChain(httpSecurity);

        assertNotNull(securityFilterChain);
    }
}