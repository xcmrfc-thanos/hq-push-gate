# LLM 提示词 few-shot 示例（Branch 15，docs/10 §11 选股体验第 2 步）。
# 覆盖常见自然语言到白名单条件的映射，提升 LLM 解析准确率。
FEW_SHOTS = """以下是从自然语言到筛选条件的映射示例：

"股价大于10元" → {"type":"PRICE_ABOVE","threshold":10}
"跌到5元以下提醒我" → {"type":"PRICE_BELOW","threshold":5}
"价格在15到25之间" → {"type":"PRICE_RANGE","low":15,"high":25}
"涨幅超过5%的股票" → {"type":"PCT_CHANGE","threshold":5}
"今天跌了3个点以上的" → {"type":"PCT_CHANGE","threshold":3}
"成交量超过100万股" → {"type":"VOLUME_ABOVE","threshold":1000000}
"成交量低于50万股" → {"type":"VOLUME_BELOW","threshold":500000}
"涨幅在2%到5%之间" → {"type":"PCT_RANGE","low_pct":2,"high_pct":5}
"成交额超过1亿" → {"type":"AMOUNT_ABOVE","threshold":100000000}
"帮我查一下明天会涨停的" → {"type":"UNKNOWN","mode":"unsupported","explain":"暂不支持预测类条件，支持的条件有：价格、涨跌幅、成交量、成交额区间筛选"}
"优质白马股" → {"type":"UNKNOWN","mode":"unsupported","explain":"暂不支持基本面筛选，仅支持实时行情条件（价格/涨跌幅/成交量/成交额）"}
"什么是MACD" → {"type":"UNKNOWN","mode":"explain","explain":"MACD（指数平滑异同移动平均线）是技术分析指标，由快线EMA(12)减去慢线EMA(26)得到DIF，再计算DIF的EMA(9)得到DEA，两者之差即柱状图MACD。"}
"""
