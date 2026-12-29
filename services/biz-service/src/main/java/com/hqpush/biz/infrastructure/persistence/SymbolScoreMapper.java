package com.hqpush.biz.infrastructure.persistence;

import org.apache.ibatis.annotations.Mapper;
import org.apache.ibatis.annotations.Param;
import org.apache.ibatis.annotations.Select;

import java.time.Instant;
import java.time.LocalDate;
import java.util.List;

/**
 * 标的日频 4 维度客观评分只读 Mapper（对应 {@code symbol_score_latest} 表）。
 */
@Mapper
public interface SymbolScoreMapper {

    String COLS = "market, symbol, score_date AS scoreDate, total_score AS totalScore, "
            + "fundamental_score AS fundamentalScore, capital_score AS capitalScore, "
            + "news_score AS newsScore, behavior_score AS behaviorScore, "
            + "weights_json::text AS weightsJson, factors_json::text AS factorsJson, "
            + "updated_at AS updatedAt";

    record ScoreRow(String market, String symbol, LocalDate scoreDate,
                    double totalScore, double fundamentalScore, double capitalScore,
                    double newsScore, double behaviorScore,
                    String weightsJson, String factorsJson, Instant updatedAt) {
    }

    @Select("SELECT " + COLS + " FROM symbol_score_latest WHERE market = #{market} AND symbol = #{symbol}")
    ScoreRow findOne(@Param("market") String market, @Param("symbol") String symbol);

    @Select("SELECT " + COLS + " FROM symbol_score_latest "
            + "WHERE market = #{market} AND symbol = ANY(CAST(#{symbols} AS text[]))")
    List<ScoreRow> findBatch(@Param("market") String market, @Param("symbols") String symbols);
}
