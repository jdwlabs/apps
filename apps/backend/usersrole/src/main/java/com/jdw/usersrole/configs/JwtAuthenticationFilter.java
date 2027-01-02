package com.jdw.usersrole.configs;

import com.jdw.usersrole.models.SecurityUser;
import com.jdw.usersrole.services.JwtService;
import com.jdw.usersrole.services.JwtUserDetailService;
import io.jsonwebtoken.JwtException;
import jakarta.servlet.FilterChain;
import jakarta.servlet.ServletException;
import jakarta.servlet.http.HttpServletRequest;
import jakarta.servlet.http.HttpServletResponse;
import lombok.AllArgsConstructor;
import lombok.NonNull;
import lombok.extern.slf4j.Slf4j;
import org.springframework.security.authentication.UsernamePasswordAuthenticationToken;
import org.springframework.security.core.context.SecurityContextHolder;
import org.springframework.security.core.userdetails.UserDetails;
import org.springframework.security.web.authentication.WebAuthenticationDetailsSource;
import org.springframework.stereotype.Component;
import org.springframework.web.filter.OncePerRequestFilter;

import java.io.IOException;

@Component
@AllArgsConstructor
@Slf4j
public class JwtAuthenticationFilter extends OncePerRequestFilter {
    private final JwtUserDetailService jwtUserDetailService;
    private final JwtService jwtService;

    @Override
    protected void doFilterInternal(
            @NonNull HttpServletRequest request,
            @NonNull HttpServletResponse response,
            @NonNull FilterChain filterChain
    ) throws ServletException, IOException {
        log.trace("Filtering for JWT authentication with: request={}", request);
        final String authorizationHeader = request.getHeader("Authorization");
        if (authorizationHeader == null || !authorizationHeader.startsWith("Bearer ")) {
            filterChain.doFilter(request, response);
            return;
        }
        try {
            final String emailAddress = jwtService.getEmailAddress(authorizationHeader);
            if (emailAddress != null && SecurityContextHolder.getContext().getAuthentication() == null) {
                UserDetails userDetails = jwtUserDetailService.loadUserByUsername(emailAddress);
                String jwtToken = jwtService.getJwtToken(authorizationHeader);
                if (jwtService.isTokenValid(jwtToken, userDetails)) {
                    requireSameAccount(jwtToken, (SecurityUser) userDetails);
                    UsernamePasswordAuthenticationToken authenticationToken = new UsernamePasswordAuthenticationToken(
                            userDetails,
                            null,
                            userDetails.getAuthorities()
                    );
                    authenticationToken.setDetails(new WebAuthenticationDetailsSource().buildDetails(request));
                    SecurityContextHolder.getContext().setAuthentication(authenticationToken);
                }
            }
        } catch (Exception exception) {
            // The message can quote the header or signature it could not read.
            log.warn("Exception while attempting to authenticate user: {}", exception.getClass().getSimpleName());
            response.setStatus(HttpServletResponse.SC_UNAUTHORIZED);
        }
        filterChain.doFilter(request, response);
    }

    // An email address can move to another account while a token naming it is still valid, so
    // the id has to agree too. Every issuer writes it as an integer; anything else is refused.
    private void requireSameAccount(String jwtToken, SecurityUser account) {
        Object userId = jwtService.extractClaim(jwtToken, claims -> claims.get("user_id"));
        boolean matches = (userId instanceof Integer || userId instanceof Long)
                && Long.valueOf(((Number) userId).longValue()).equals(account.getUserId());
        if (!matches) {
            throw new JwtException("Token user id does not match the account");
        }
    }

    @Override
    protected boolean shouldNotFilterErrorDispatch() {
        log.trace("Should not filter error dispatch called");
        return false;
    }

}
