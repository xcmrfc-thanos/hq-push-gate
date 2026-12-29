"""Built-in few-shot examples covering all 20 condition types and 16 sort options."""
from __future__ import annotations

FEW_SHOTS = """以下是从自然语言到筛选条件的映射示例：

"股价大于10元" → {"type":"PRICE_ABOVE","threshold":10}
"跌到5元以下提醒我" → {"type":"PRICE_BELOW","threshold":5}
"价格在15到25之间" → {"type":"PRICE_RANGE","low":15,"high":25}
"涨幅超过5%的股票" → {"type":"PCT_CHANGE","threshold":5}
"今天跌了3个点以上的" → {"type":"PCT_CHANGE","threshold":3,"direction":"down"}
"成交量超过100万股" → {"type":"VOLUME_ABOVE","threshold":1000000}
"成交量低于50万股" → {"type":"VOLUME_BELOW","threshold":500000}
"涨幅在2%到5%之间" → {"type":"PCT_RANGE","low_pct":2,"high_pct":5}
"成交额超过1亿" → {"type":"AMOUNT_ABOVE","threshold":100000000}
"振幅超过6%" → {"type":"AMPLITUDE_ABOVE","threshold":6}
"今天涨停的股票" → {"type":"LIMIT_UP"}
"均线多头排列" → {"type":"MA_BULL"}
"MACD金叉" → {"type":"MACD_GOLDEN"}
"MACD死叉" → {"type":"MACD_DEATH"}
"RSI低于30超卖" → {"type":"RSI_BELOW","threshold":30}
"RSI高于70" → {"type":"RSI_ABOVE","threshold":70}
"创20日新高" → {"type":"NEW_HIGH","period":20}
"创60日新高" → {"type":"NEW_HIGH","period":60}
"连续上涨3天" → {"type":"CONSEC_UP","days":3}
"连续下跌4天" → {"type":"CONSEC_DOWN","days":4}
"站上20日均线" → {"type":"ABOVE_MA","period":20}
"站上60日均线" → {"type":"ABOVE_MA","period":60}
"5日量比大于2.5倍" → {"type":"VOL_RATIO_ABOVE","threshold":2.5}
"帮我查一下明天会涨停的" → {"type":"UNKNOWN","mode":"unsupported","explain":"暂不支持预测类条件，支持的条件有：价格、涨跌幅、成交量、成交额、振幅、涨停、均线、MACD、RSI、新高、连涨连跌、站上均线、量比与组合条件"}
"优质白马股" → {"type":"UNKNOWN","mode":"unsupported","explain":"暂不支持仅凭自然语言直接做基本面条件解析，可在多轮对话用 filters 指定 PE/市值/换手率/主力净流入/ROE/行业/概念等过滤"}
"什么是MACD" → {"type":"UNKNOWN","mode":"explain","explain":"MACD（指数平滑异同移动平均线）是技术分析指标，由快线EMA(12)减去慢线EMA(26)得到DIF，再计算DIF的EMA(9)得到DEA，两者之差即柱状图MACD。"}

多轮对话排序关键词参考（sort_by 白名单，全部 21 种）：
"按涨幅从高到低" → "sort_by":"pct_desc"
"按涨幅从低到高" → "sort_by":"pct_asc"
"按成交额排" → "sort_by":"amount_desc"
"按成交量排" → "sort_by":"volume_desc"
"按股价从高到低" → "sort_by":"last_desc"
"按股价从低到高" → "sort_by":"last_asc"
"按市盈率从低到高" → "sort_by":"pe_asc"
"按市盈率从高到低" → "sort_by":"pe_desc"
"按总市值从高到低" → "sort_by":"market_cap_desc"
"按总市值从低到高" → "sort_by":"market_cap_asc"
"按换手率从高到低" → "sort_by":"turnover_desc"
"按主力净流入从高到低" → "sort_by":"main_inflow_desc"
"按ROE从高到低" → "sort_by":"roe_desc"
"按量比从高到低" → "sort_by":"vol_ratio_desc"
"按RSI从低到高" → "sort_by":"rsi_asc"
"按振幅从高到低" → "sort_by":"amplitude_desc"
"按综合评分从高到低" → "sort_by":"score_total_desc"
"按基本面评分从高到低" → "sort_by":"score_fundamental_desc"
"按资金面评分从高到低" → "sort_by":"score_capital_desc"
"按消息面评分从高到低" → "sort_by":"score_news_desc"
"按盘面行为评分从高到低" → "sort_by":"score_behavior_desc"
"""
