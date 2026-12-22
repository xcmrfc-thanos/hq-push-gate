import type { ScreenFilters } from "@hq/shared";
import { Button, Card, Checkbox, InputNumber, Select, Space, Switch, Tag, Typography } from "antd";
import { useState } from "react";
import { countActiveFilters, FILTER_BOARD_OPTIONS, setFilter } from "../lib/filters";

export interface FilterPanelProps {
  value: ScreenFilters;
  onChange: (next: ScreenFilters) => void;
  /** 行业/概念候选（可选，来自后端或已有标签；允许自由输入） */
  industryOptions?: readonly string[];
  conceptOptions?: readonly string[];
  defaultOpen?: boolean;
}

interface SingleField {
  key: keyof ScreenFilters;
  label: string;
  placeholder: string;
}

const SINGLE_FIELDS: readonly SingleField[] = [
  { key: "pb_max", label: "PB 上限", placeholder: "PB ≤" },
  { key: "roe_min", label: "ROE 下限 (%)", placeholder: "ROE ≥" },
  { key: "turnover_min", label: "换手率下限 (%)", placeholder: "换手率 ≥" },
  { key: "vol_ratio_min", label: "量比下限", placeholder: "量比 ≥" },
  { key: "main_inflow_min", label: "主力净流入下限 (元)", placeholder: "主力净流入 ≥" },
  { key: "main_inflow_pct_min", label: "主力净流入占比下限 (%)", placeholder: "占比 ≥" },
];

/**
 * 可视化 ScreenFilters 筛选栏（折叠面板）：
 * 与 AI 对话解析出的 filters 双向同步——父级传入 value 即实时回显，任意控件改动即时回传 onChange。
 */
export function FilterPanel({
  value,
  onChange,
  industryOptions = [],
  conceptOptions = [],
  defaultOpen = true,
}: FilterPanelProps) {
  const [open, setOpen] = useState(defaultOpen);
  const activeCount = countActiveFilters(value);

  const setNum = (key: keyof ScreenFilters, v: number | null) => {
    onChange(setFilter(value, key, typeof v === "number" && !Number.isNaN(v) ? v : undefined));
  };

  return (
    <Card
      size="small"
      style={{ marginTop: 10 }}
      title={
        <Space size={6}>
          <Typography.Text strong>可视化筛选栏</Typography.Text>
          {activeCount > 0 && (
            <Tag color="purple" style={{ marginInlineEnd: 0 }}>
              {activeCount} 项生效
            </Tag>
          )}
          <Typography.Text type="secondary" style={{ fontSize: 12, fontWeight: 400 }}>
            与 AI 对话解析条件双向同步
          </Typography.Text>
        </Space>
      }
      extra={
        <Button
          size="small"
          type="text"
          aria-expanded={open}
          aria-label={open ? "收起筛选栏" : "展开筛选栏"}
          onClick={() => setOpen((v) => !v)}
        >
          {open ? "收起" : "展开"}
        </Button>
      }
    >
      {open && (
        <Space orientation="vertical" size={10} style={{ width: "100%" }}>
          <Space wrap size={16}>
            <Space size={6}>
              <Typography.Text style={{ fontSize: 13 }}>排除 ST / *ST</Typography.Text>
              <Switch
                size="small"
                aria-label="排除 ST / *ST"
                checked={value.exclude_st === true}
                onChange={(checked) => onChange(setFilter(value, "exclude_st", checked ? true : undefined))}
              />
            </Space>
            <Space size={6} align="start">
              <Typography.Text style={{ fontSize: 13 }}>板块</Typography.Text>
              <Checkbox.Group
                aria-label="板块多选"
                value={value.boards ?? []}
                options={FILTER_BOARD_OPTIONS.map((b) => ({ value: b.value, label: b.label }))}
                onChange={(vals) => onChange(setFilter(value, "boards", vals.length > 0 ? vals : undefined))}
              />
            </Space>
          </Space>

          <Space wrap size={10}>
            <Space size={4}>
              <Typography.Text style={{ fontSize: 13 }}>行业</Typography.Text>
              <Select
                mode="tags"
                size="small"
                allowClear
                aria-label="行业标签"
                placeholder="输入行业，回车添加"
                style={{ minWidth: 220 }}
                value={value.industries ?? []}
                options={industryOptions.map((v) => ({ value: v, label: v }))}
                onChange={(vals: string[]) =>
                  onChange(setFilter(value, "industries", vals.length > 0 ? vals : undefined))
                }
              />
            </Space>
            <Space size={4}>
              <Typography.Text style={{ fontSize: 13 }}>概念</Typography.Text>
              <Select
                mode="tags"
                size="small"
                allowClear
                aria-label="概念标签"
                placeholder="输入概念，回车添加"
                style={{ minWidth: 220 }}
                value={value.concepts ?? []}
                options={conceptOptions.map((v) => ({ value: v, label: v }))}
                onChange={(vals: string[]) =>
                  onChange(setFilter(value, "concepts", vals.length > 0 ? vals : undefined))
                }
              />
            </Space>
          </Space>

          <Space wrap size={10}>
            <Space size={4}>
              <Typography.Text style={{ fontSize: 13 }}>PE</Typography.Text>
              <InputNumber
                size="small"
                aria-label="PE 下限"
                placeholder="下限"
                style={{ width: 92 }}
                value={value.pe_min ?? null}
                onChange={(v) => setNum("pe_min", v)}
              />
              <Typography.Text type="secondary">~</Typography.Text>
              <InputNumber
                size="small"
                aria-label="PE 上限"
                placeholder="上限"
                style={{ width: 92 }}
                value={value.pe_max ?? null}
                onChange={(v) => setNum("pe_max", v)}
              />
            </Space>
            <Space size={4}>
              <Typography.Text style={{ fontSize: 13 }}>总市值</Typography.Text>
              <InputNumber
                size="small"
                aria-label="总市值下限 (元)"
                placeholder="下限(元)"
                style={{ width: 120 }}
                value={value.market_cap_min ?? null}
                onChange={(v) => setNum("market_cap_min", v)}
              />
              <Typography.Text type="secondary">~</Typography.Text>
              <InputNumber
                size="small"
                aria-label="总市值上限 (元)"
                placeholder="上限(元)"
                style={{ width: 120 }}
                value={value.market_cap_max ?? null}
                onChange={(v) => setNum("market_cap_max", v)}
              />
            </Space>
            {SINGLE_FIELDS.map((field) => (
              <Space key={field.key} size={4}>
                <Typography.Text style={{ fontSize: 13 }}>{field.label}</Typography.Text>
                <InputNumber
                  size="small"
                  aria-label={field.label}
                  placeholder={field.placeholder}
                  style={{ width: 112 }}
                  value={(value[field.key] as number | undefined) ?? null}
                  onChange={(v) => setNum(field.key, v)}
                />
              </Space>
            ))}
          </Space>
        </Space>
      )}
    </Card>
  );
}
