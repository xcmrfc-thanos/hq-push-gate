package com.hqpush.biz.interfaces;

import com.hqpush.biz.application.KlineService;
import com.hqpush.biz.application.ApiResult;

import com.hqpush.biz.application.QuoteService;
import com.hqpush.biz.config.CurrentUserId;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.*;

import java.util.List;
import java.util.Map;

/** 行情快照与搜索（GET /api/v1/quote/*，docs/04 §6；U1 收尾：服务内 JWT 复核，docs/11 §4）。 */
@RestController
@RequestMapping("/api/v1/quote")
public class QuoteController {

    private final QuoteService quotes;
    private final KlineService klines;

    public QuoteController(QuoteService quotes, KlineService klines) {
        this.quotes = quotes;
        this.klines = klines;
    }

    /** 批量最新快照（≤50 symbol，docs/04 §6）。 */
    @GetMapping("/snapshot")
    public Map<String, Object> snapshot(@CurrentUserId String userId,
                                        @RequestParam String market,
                                        @RequestParam List<String> symbols) {
        if (symbols.size() > 50) {
            throw new IllegalArgumentException("too many symbols");
        }
        return ApiResult.ok(quotes.snapshot(market, symbols));
    }

    /** 历史K线：缓存→CK（docs/04 §6）；period 1/5 基期，15/30/60/1440 由 1m 滚动聚合。 */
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
        return ResponseEntity.ok(ApiResult.ok(
                klines.klines(market, symbol, period, start, end, limit)));
    }

    /** 标的搜索：symbol_meta 按 code/name 模糊检索（兼容 keyword/q 参数，可选 market 过滤）。 */
    @GetMapping("/search")
    public Map<String, Object> search(@CurrentUserId String userId,
                                      @RequestParam(value = "keyword", required = false) String keyword,
                                      @RequestParam(value = "q", required = false) String q,
                                      @RequestParam(value = "market", required = false) String market) {
        String k = (keyword != null && !keyword.isBlank()) ? keyword : q;
        return ApiResult.ok(quotes.search(k, market));
    }
}
