package com.hqpush.biz.domain;

import org.apache.ibatis.annotations.Mapper;
import org.apache.ibatis.annotations.Param;
import org.apache.ibatis.annotations.Select;

import java.util.List;
import java.util.Map;

/** 标的元数据只读查询（symbol_meta，docs/10 §3.2 第 6 步订阅存在性校验，Step1 D10-1）。 */
@Mapper
public interface SymbolMetaMapper {

    @Select("SELECT COUNT(*) FROM symbol_meta WHERE market = #{market} AND symbol = #{symbol} AND status = 1")
    int countListed(@Param("market") String market, @Param("symbol") String symbol);

    /**
     * 按代码(symbol) / 名称(name) 模糊搜索上市标的，最多返回 20 条，可按 market 过滤。
     * pattern 必须由调用方转义 LIKE 通配符（%/_/\）并包裹 % 前后缀；SQL 固定 ESCAPE '\' 防通配符注入。
     */
    @Select("<script>"
            + "SELECT market, symbol, name, board, market_board AS \"marketBoard\", industry, "
            + "is_st AS \"isSt\", status FROM symbol_meta "
            + "WHERE status = 1 AND (symbol LIKE #{pattern} ESCAPE '\\' OR name LIKE #{pattern} ESCAPE '\\') "
            + "<if test='market != null'> AND market = #{market}</if> "
            + "ORDER BY market, symbol LIMIT 20"
            + "</script>")
    List<Map<String, Object>> search(@Param("pattern") String pattern, @Param("market") String market);
}
