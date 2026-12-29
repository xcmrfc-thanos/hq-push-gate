package com.hqpush.biz.interfaces.controller;

import com.hqpush.biz.application.SymbolScoreService;
import com.hqpush.biz.application.exception.BadRequestException;
import com.hqpush.biz.config.CurrentUserId;
import com.hqpush.biz.interfaces.dto.ApiResult;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RequestBody;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

import java.util.List;
import java.util.Map;

/**
 * 标的 4 维度客观评分查询接口（{@code /api/v1/scores/*}）。
 */
@RestController
@RequestMapping("/api/v1/scores")
public class ScoreController {

    public record BatchScoreRequest(String market, List<String> symbols) {
    }

    private final SymbolScoreService scores;

    public ScoreController(SymbolScoreService scores) {
        this.scores = scores;
    }

    @GetMapping("/{market}/{symbol}")
    public Map<String, Object> latest(@CurrentUserId String userId,
                                      @PathVariable("market") String market,
                                      @PathVariable("symbol") String symbol) {
        return ApiResult.ok(scores.getLatest(market, symbol));
    }

    @PostMapping("/batch")
    public Map<String, Object> batch(@CurrentUserId String userId,
                                     @RequestBody(required = false) BatchScoreRequest body) {
        if (body == null) {
            throw new BadRequestException("request body required");
        }
        return ApiResult.ok(scores.getBatch(body.market(), body.symbols()));
    }
}
