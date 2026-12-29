import {
  DEMO_SYMBOLS,
  fmtPrice,
  fmtVol,
  joinSymbol,
  marketLabel,
  normalizeSymbolKey,
  type QuoteSearchItem,
  splitSymbol,
} from "@hq/shared";
import { DEFAULT_WATCHLIST_GROUP_ID, errorMessage, PctText, useDebounce, watchlistStore } from "@hq/web-core";
import { useQuery } from "@tanstack/react-query";
import { Button, Input, List, PullToRefresh } from "antd-mobile";
import { memo, useCallback, useMemo, useState } from "react";
import { useNavigate } from "react-router-dom";
import { api, realtime, useQuote, useQuoteSubscription } from "@/shared/api";
import { toast } from "@/shared/ui/toast";

const DEMO_KEYS = DEMO_SYMBOLS.map((s) => joinSymbol("A_SHARE", s));
const EMPTY_SYMBOLS: readonly string[] = [];
const SEARCH_DEBOUNCE_MS = 250;

function searchItemKey(item: QuoteSearchItem): string {
  return normalizeSymbolKey(item.symbol || item.code || "", item.market || "A_SHARE");
}

function rttLabel(connection: string, rttMs: number | null): string {
  if (connection !== "open") return "WS 未连接";
  if (rttMs == null) return "WS RTT —";
  return `WS RTT ${rttMs}ms`;
}

function rttColor(connection: string, rttMs: number | null): string {
  if (connection !== "open" || rttMs == null) return "#8c8c8c";
  if (rttMs < 100) return "#237804";
  if (rttMs < 300) return "#ad6800";
  return "#a8071a";
}

interface QuoteRowProps {
  symbolKey: string;
  onOpen: (symbolKey: string) => void;
}

const QuoteRow = memo(function QuoteRow({ symbolKey, onOpen }: QuoteRowProps) {
  const quote = useQuote(symbolKey);
  const { market, symbol } = splitSymbol(symbolKey);
  return (
    <List.Item
      clickable
      arrowIcon
      extra={<PctText value={quote?.pct} />}
      description={quote ? `成交量 ${fmtVol(quote.vol)} · ${new Date(quote.ts).toLocaleTimeString()}` : "等待推送…"}
      onClick={() => onOpen(symbolKey)}
    >
      {symbol}
      {market && market !== "A_SHARE" && (
        <span style={{ marginLeft: 6, fontSize: 11, color: "#8c8c8c" }}>{marketLabel(market)}</span>
      )}
      <span className="num" style={{ marginLeft: 12, fontWeight: 600 }}>
        {quote ? fmtPrice(quote.last) : "—"}
      </span>
    </List.Item>
  );
});

/** 行情：顶部搜索加自选 + WS RTT 延迟标签；WS 推送为主，下拉刷新走 REST 快照校准。 */
export function QuotesPage() {
  const nav = useNavigate();
  const [keyword, setKeyword] = useState("");
  const debouncedKeyword = useDebounce(keyword, SEARCH_DEBOUNCE_MS);
  const q = debouncedKeyword.trim();
  const watched = watchlistStore((s) => s.groups.find((g) => g.id === s.activeGroupId)?.symbols ?? EMPTY_SYMBOLS);
  const activeGroupId = watchlistStore((s) => s.activeGroupId);
  const addSymbols = watchlistStore((s) => s.addSymbols);
  const keys = useMemo(() => {
    const merged: string[] = [];
    const seen = new Set<string>();
    for (const key of [...watched, ...DEMO_KEYS]) {
      if (seen.has(key)) continue;
      seen.add(key);
      merged.push(key);
    }
    return merged;
  }, [watched]);
  const watchedSet = useMemo(() => new Set(watched), [watched]);
  useQuoteSubscription(keys);
  const connection = realtime.store((s) => s.connection);
  const rttMs = realtime.store((s) => s.lastRttMs);

  const search = useQuery({
    queryKey: ["quote", "search", q],
    queryFn: ({ signal }) => api.searchQuotes(q, undefined, { signal }),
    enabled: q.length > 0,
    staleTime: 10_000,
  });
  const results = q.length > 0 ? (search.data ?? []) : [];
  const openKline = useCallback(
    (symbolKey: string) => nav(`/quotes/kline?symbol=${encodeURIComponent(symbolKey)}`),
    [nav],
  );

  const onAdd = (item: QuoteSearchItem, key: string) => {
    if (!key) return;
    const groupId = watchlistStore.getState().groups.some((g) => g.id === activeGroupId)
      ? activeGroupId
      : DEFAULT_WATCHLIST_GROUP_ID;
    addSymbols(groupId, [key]);
    toast.success(`已将 ${item.name ?? item.code ?? item.symbol} 加入自选`);
    setKeyword("");
  };

  return (
    <div className="fade-in">
      <div style={{ padding: "10px 12px 0" }}>
        <div
          style={{
            display: "flex",
            alignItems: "center",
            justifyContent: "space-between",
            gap: 8,
            marginBottom: 8,
          }}
        >
          <search style={{ flex: 1 }}>
            <Input
              placeholder="搜索代码/名称添加自选"
              aria-label="搜索代码或名称添加自选"
              value={keyword}
              onChange={setKeyword}
              clearable
            />
          </search>
          <span
            data-testid="ws-rtt"
            className="num"
            title="WebSocket 实时延迟"
            style={{
              flex: "none",
              fontSize: 12,
              fontWeight: 600,
              color: rttColor(connection, rttMs),
            }}
          >
            {rttLabel(connection, rttMs)}
          </span>
        </div>

        {q.length > 0 && (
          <div data-testid="quote-search-results" style={{ marginBottom: 8 }}>
            {search.isError ? (
              <div role="alert" style={{ fontSize: 13, color: "#a8071a", padding: "4px 0" }}>
                搜索失败：{errorMessage(search.error)}
                <button type="button" className="link-button" onClick={() => void search.refetch()}>
                  重试
                </button>
              </div>
            ) : search.isPending ? (
              <div className="empty-hint">搜索中…</div>
            ) : results.length === 0 ? (
              <div className="empty-hint">未找到匹配标的</div>
            ) : (
              <List header={`搜索结果 · ${results.length}`}>
                {results.map((item, index) => {
                  const key = searchItemKey(item);
                  const added = !key || watchedSet.has(key);
                  const code = item.symbol || item.code || "—";
                  return (
                    <List.Item
                      key={key || `${item.market ?? ""}:${code}:${item.name ?? index}`}
                      description={item.market ? marketLabel(item.market) : undefined}
                      extra={
                        <Button
                          size="mini"
                          color="primary"
                          fill="outline"
                          disabled={added}
                          onClick={() => onAdd(item, key)}
                        >
                          {added ? "已自选" : "加自选"}
                        </Button>
                      }
                    >
                      <span>{code}</span>
                      {item.name && <span style={{ marginLeft: 8, color: "#666" }}>{item.name}</span>}
                    </List.Item>
                  );
                })}
              </List>
            )}
          </div>
        )}
      </div>

      <PullToRefresh onRefresh={() => realtime.refreshSnapshots(keys)}>
        <List header="实时行情 · 下拉刷新">
          {keys.map((key) => (
            <QuoteRow key={key} symbolKey={key} onOpen={openKline} />
          ))}
        </List>
      </PullToRefresh>
    </div>
  );
}
