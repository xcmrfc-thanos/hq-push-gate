package com.hqpush.biz.interfaces.controller;

import com.hqpush.biz.application.KlineService;
import com.hqpush.biz.application.QuoteService;
import com.hqpush.biz.config.CurrentUserId;
import com.hqpush.biz.interfaces.dto.ApiResult;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RequestParam;
import org.springframework.web.bind.annotation.RestController;

import java.util.List;
import java.util.Map;

/**
 * 行情快照、历史 K 线与标的检索接口（{@code /api/v1/quote/*}）。
 */
@RestController
@RequestMapping("/api/v1/quote")
public class QuoteController {

    private final QuoteService quotes;
    private final KlineService klines;

    public QuoteController(QuoteService quotes, KlineService klines) {
        this.quotes = quotes;
        this.klines = klines;
    }

    @GetMapping("/snapshot")
    public Map<String, Object> snapshot(@CurrentUserId String userId,
                                        @RequestParam String market,
                                        @RequestParam List<String> symbols) {
        if (symbols.size() > 50) {
            throw new IllegalArgumentException("too many symbols");
        }
        return ApiResult.ok(quotes.snapshot(market, symbols));
    }

    @GetMapping("/kline")
    public ResponseEntity<Map<String, Object>> kline(@CurrentUserId String userId,
                                                     @RequestParam String market,
                                                     @RequestParam String symbol,
                                                     @RequestParam Integer period,
                                                     @RequestParam(required = false) Long start,
                                                     @RequestParam(required = false) Long end,
                                                     @RequestParam(defaultValue = "300") Integer limit) throws Exception {
        if (!KlineService.isValidPeriod(period)) {
            return ResponseEntity.badRequest().body(ApiResult.err(40001, "invalid period"));
        }
        if (!KlineService.isValidLimit(limit)) {
            return ResponseEntity.badRequest().body(ApiResult.err(40001, "invalid limit"));
        }
        return ResponseEntity.ok(ApiResult.ok(klines.klines(market, symbol, period, start, end, limit)));
    }

    /** 标的模糊检索（单一规范查询参数 {@code keyword}，可选 {@code market} 过滤）。 */
    @GetMapping("/search")
    public Map<String, Object> search(@CurrentUserId String userId,
                                      @RequestParam(value = "keyword", required = false) String keyword,
                                      @RequestParam(value = "market", required = false) String market) {
        return ApiResult.ok(quotes.search(keyword, market));
    }
}
