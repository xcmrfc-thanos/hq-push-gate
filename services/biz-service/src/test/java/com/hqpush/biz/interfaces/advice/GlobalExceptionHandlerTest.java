package com.hqpush.biz.interfaces.advice;

import com.hqpush.biz.application.exception.ConflictException;
import com.hqpush.biz.application.exception.ForbiddenException;
import com.hqpush.biz.application.exception.NotFoundException;
import com.hqpush.biz.application.exception.RateLimitExceededException;
import org.junit.jupiter.api.Test;
import org.springframework.dao.DataIntegrityViolationException;
import org.springframework.http.HttpInputMessage;
import org.springframework.http.HttpStatus;
import org.springframework.http.ResponseEntity;
import org.springframework.http.converter.HttpMessageNotReadableException;
import org.springframework.mock.web.MockHttpServletResponse;
import org.springframework.web.bind.MissingServletRequestParameterException;
import org.springframework.web.method.annotation.MethodArgumentTypeMismatchException;

import java.util.Map;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.Mockito.mock;

/** GlobalExceptionHandler 单测：DomainException、DataIntegrityViolation(409) 与 Spring MVC 解析错误(400)。 */
class GlobalExceptionHandlerTest {

    private final GlobalExceptionHandler handler = new GlobalExceptionHandler();

    @Test
    void mapsDomainExceptionsAndRetryAfterHeaders() {
        MockHttpServletResponse resp = new MockHttpServletResponse();
        ResponseEntity<Map<String, Object>> rl = handler.handleDomain(new RateLimitExceededException(45), resp);
        assertEquals(HttpStatus.TOO_MANY_REQUESTS, rl.getStatusCode());
        assertEquals("45", rl.getHeaders().getFirst("Retry-After"));
        assertEquals(42901, rl.getBody().get("code"));

        ResponseEntity<Map<String, Object>> nf = handler.handleDomain(new NotFoundException("missing"), resp);
        assertEquals(HttpStatus.NOT_FOUND, nf.getStatusCode());
        assertEquals(40401, nf.getBody().get("code"));

        ResponseEntity<Map<String, Object>> fb = handler.handleDomain(new ForbiddenException(40310, "no sms"), resp);
        assertEquals(HttpStatus.FORBIDDEN, fb.getStatusCode());
        assertEquals(40310, fb.getBody().get("code"));

        ResponseEntity<Map<String, Object>> cf = handler.handleDomain(new ConflictException("dup"), resp);
        assertEquals(HttpStatus.CONFLICT, cf.getStatusCode());
        assertEquals(40902, cf.getBody().get("code"));
    }

    @Test
    void mapsDataIntegrityViolationTo409AndMvcParseErrorsTo400() {
        Map<String, Object> dup = handler.dataIntegrityViolation(new DataIntegrityViolationException("unique"));
        assertEquals(40902, dup.get("code"));

        Map<String, Object> missing = handler.badRequest(
                new MissingServletRequestParameterException("market", "String"));
        assertEquals(40010, missing.get("code"));
        assertTrue(String.valueOf(missing.get("msg")).contains("market"));

        Map<String, Object> mismatch = handler.badRequest(
                new MethodArgumentTypeMismatchException("abc", Integer.class, "limit", null, null));
        assertEquals(40010, mismatch.get("code"));
        assertTrue(String.valueOf(mismatch.get("msg")).contains("limit"));

        Map<String, Object> unreadable = handler.badRequest(
                new HttpMessageNotReadableException("bad json", mock(HttpInputMessage.class)));
        assertEquals(40010, unreadable.get("code"));
        assertEquals("malformed request body", unreadable.get("msg"));
    }
}
