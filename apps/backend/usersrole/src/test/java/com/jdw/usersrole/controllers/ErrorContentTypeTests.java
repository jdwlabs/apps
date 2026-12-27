package com.jdw.usersrole.controllers;

import com.jdw.usersrole.exceptions.ResourceNotFoundException;
import com.jdw.usersrole.services.ProfileService;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.NullSource;
import org.junit.jupiter.params.provider.ValueSource;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.http.HttpHeaders;
import org.springframework.security.test.context.support.WithMockUser;
import org.springframework.test.context.bean.override.mockito.MockitoBean;
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.test.web.servlet.request.MockHttpServletRequestBuilder;
import org.springframework.test.web.servlet.setup.MockMvcBuilders;
import org.springframework.web.context.WebApplicationContext;

import static org.mockito.Mockito.when;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.content;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.header;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

/** The type of an error body must not depend on what the client says it accepts. */
@Tag("fast")
@Tag("integration")
@SpringBootTest
class ErrorContentTypeTests {
    @Autowired
    private WebApplicationContext context;

    @MockitoBean
    private ProfileService profileService;

    @ParameterizedTest
    @NullSource
    @ValueSource(strings = {"application/json", "application/json, text/plain, */*"})
    @WithMockUser(authorities = "ADMIN")
    void aMissingProfileIsAnsweredAsPlainText(String accept) throws Exception {
        String message = "Profile not found with user id 7";
        when(profileService.getProfileByUserId(7L)).thenThrow(new ResourceNotFoundException(message));
        MockMvc mockMvc = MockMvcBuilders.webAppContextSetup(context).build();
        MockHttpServletRequestBuilder request = get("/api/profiles/by-user/7");
        if (accept != null) {
            request.header(HttpHeaders.ACCEPT, accept);
        }

        mockMvc.perform(request)
                .andExpect(status().isNotFound())
                .andExpect(header().string(HttpHeaders.CONTENT_TYPE, "text/plain;charset=UTF-8"))
                .andExpect(content().string(message));
    }
}
