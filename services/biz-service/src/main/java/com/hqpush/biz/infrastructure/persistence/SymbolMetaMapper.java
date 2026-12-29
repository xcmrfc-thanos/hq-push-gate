package com.hqpush.biz.infrastructure.persistence;

import org.apache.ibatis.annotations.Mapper;
import org.apache.ibatis.annotations.Param;
import org.apache.ibatis.annotations.Select;

import java.util.List;
import java.util.Map;

/**
 * 标的元数据只读查询 Mapper（对应 {@code symbol_meta} 表，{@code is_st} 为原生 BOOLEAN）。
 */
@Mapper
public interface SymbolMetaMapper {

    @Select("SELECT COUNT(*) FROM symbol_meta WHERE market = #{market} AND symbol = #{symbol} AND status = 1")
    int countListed(@Param("market") String market, @Param("symbol") String symbol);

    /**
     * 按代码或名称模糊搜索上市标的（最多 20 条）；{@code pattern} 须由调用方完成 LIKE 通配符转义。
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
