import { type AISortOption, MARKETS, marketLabel, type ScreenFilters, type ScreenFilterTag } from "@hq/shared";
import { Button, Card, Selector, Switch } from "antd-mobile";

interface ScreenerFiltersProps {
  market: string;
  onMarketChange: (next: string) => void;
  sortBy: string;
  sortOptions: readonly AISortOption[];
  onSortChange: (next: string) => void;
  filters: ScreenFilters;
  activeFilters: readonly ScreenFilterTag[];
  boardOptions: Array<{ value: string; label: string }>;
  onFiltersChange: (next: ScreenFilters) => void;
  onRemoveFilter: (key: keyof ScreenFilters) => void;
}

/** 选股市场、排序与过滤条件卡片（支持 ST 排除、板块多选与已生效标签快捷移除）。 */
export function ScreenerFilters({
  market,
  onMarketChange,
  sortBy,
  sortOptions,
  onSortChange,
  filters,
  activeFilters,
  boardOptions,
  onFiltersChange,
  onRemoveFilter,
}: ScreenerFiltersProps) {
  return (
    <>
      <div style={{ marginBottom: 8 }}>
        <div style={{ fontSize: 12, color: "#666", marginBottom: 4 }}>市场</div>
        <Selector
          options={MARKETS.map((m) => ({ label: marketLabel(m), value: m }))}
          value={[market]}
          onChange={(v) => {
            const next = v[0];
            if (next) onMarketChange(next);
          }}
        />
      </div>

      <div style={{ marginBottom: 8 }}>
        <div style={{ fontSize: 12, color: "#666", marginBottom: 4 }}>排序</div>
        <Selector
          options={[...sortOptions]}
          value={[sortBy]}
          onChange={(v) => {
            const next = v[0];
            if (next) onSortChange(next);
          }}
        />
      </div>

      <Card title="筛选器" style={{ marginBottom: 10 }}>
        <div style={{ display: "flex", alignItems: "center", gap: 8, marginBottom: 8 }}>
          <Switch
            checked={filters.exclude_st === true}
            onChange={(v) => {
              const next = { ...filters };
              if (v) next.exclude_st = true;
              else delete next.exclude_st;
              onFiltersChange(next);
            }}
            checkedText="排除 ST"
            uncheckedText="排除 ST"
          />
        </div>
        <div style={{ fontSize: 12, color: "#666", marginBottom: 4 }}>板块</div>
        <Selector
          multiple
          options={boardOptions}
          value={filters.boards ?? []}
          onChange={(v) => {
            const next = { ...filters };
            if (v.length > 0) next.boards = v;
            else delete next.boards;
            onFiltersChange(next);
          }}
        />
        {activeFilters.length > 0 && (
          <div style={{ display: "flex", gap: 6, flexWrap: "wrap", marginTop: 8 }}>
            {activeFilters.map((f) => (
              <Button key={f.key} size="mini" fill="outline" onClick={() => onRemoveFilter(f.key)}>
                {f.label} ✕
              </Button>
            ))}
          </div>
        )}
      </Card>
    </>
  );
}
