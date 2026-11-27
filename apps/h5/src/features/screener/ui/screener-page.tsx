import {
  type AIQueryResp,
  conditionToRuleInput,
  describeCondition,
  fmtPrice,
  fmtVol,
  type GroupKey,
  isGroupNode,
  validateCondition,
} from "@hq/shared";
import { aiMetaQuery, queryKeys, useInvalidatingMutation } from "@hq/web-core";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Button, ErrorBlock, Input, List, Picker, Radio, Selector, Switch } from "antd-mobile";
import { type ComponentProps, useState } from "react";
import { api } from "@/shared/api";
import { PctText } from "@/shared/ui/pct-text";
import { toast } from "@/shared/ui/toast";
import { compileDrafts, type LeafDraft } from "../lib/compile";

const RESULT_LIMIT = 20;
const SUBSCRIBE_MARKET = "A_SHARE";

/** AI 选股轻编排（B29）：条件行组件式增删 + 且/或切换（移动端不做嵌套组），
 * 编译为 schema v2 条件 → 白名单校验 → /ai/screen 直查；订阅以产出结果的条件为准，与 pc 同源映射。 */
export function ScreenerPage() {
  const meta = useQuery(aiMetaQuery(api));
  const [drafts, setDrafts] = useState<LeafDraft[] | null>(null);
  const [joiner, setJoiner] = useState<GroupKey>("all");
  const [pickerIdx, setPickerIdx] = useState<number | null>(null);
  const screen = useMutation({ mutationFn: (c: Record<string, unknown>) => api.aiScreen(c, RESULT_LIMIT) });
  const createRule = useInvalidatingMutation(api.createRule.bind(api), [queryKeys.rules()]);

  const types = meta.data?.query_types ?? [];
  const items = drafts ?? (types[0] ? [{ meta: types[0], values: {} }] : []);
  const result: AIQueryResp | undefined = screen.data;
  const resultIsGroup = result ? isGroupNode(result.condition) : false;

  const patch = (idx: number, next: Partial<LeafDraft>) =>
    setDrafts(items.map((x, i) => (i === idx ? { ...x, ...next } : x)));
  const setValue = (idx: number, name: string, v: string | boolean | undefined) => {
    const item = items[idx];
    if (item) patch(idx, { values: { ...item.values, [name]: v } });
  };

  const run = () => {
    const condition = compileDrafts(items, joiner);
    if (!condition || !meta.data) return toast.info("先添加条件");
    const problems = validateCondition(condition, meta.data);
    if (problems.length > 0) return toast.info(problems[0] ?? "条件不完整");
    screen.mutate(condition, { onError: (e) => toast.error(e) });
  };

  const subscribe = (symbol: string) => {
    if (!result) return;
    const mapped = conditionToRuleInput(result.condition, SUBSCRIBE_MARKET, symbol);
    if (!mapped.ok) return toast.info(mapped.reason);
    createRule.mutate(mapped.rule, {
      onSuccess: () => toast.success(`${symbol} 预警已创建`),
      onError: (e) => toast.error(e),
    });
  };

  if (meta.isError) {
    return (
      <ErrorBlock status="default" title="条件元数据加载失败" description="">
        <Button color="primary" size="small" onClick={() => void meta.refetch()}>
          重试
        </Button>
      </ErrorBlock>
    );
  }

  const typeColumns: ComponentProps<typeof Picker>["columns"] = [types.map((t) => ({ label: t.label, value: t.type }))];

  return (
    <div style={{ padding: 12 }}>
      {meta.data && (
        <div style={{ marginBottom: 10 }}>
          {items.map((it, idx) => (
            // biome-ignore lint/suspicious/noArrayIndexKey: 草稿行无稳定 id，输入均受控
            <div key={idx} className="cond-row">
              <Button size="mini" fill="outline" onClick={() => setPickerIdx(idx)}>
                {it.meta.label}
              </Button>
              {it.meta.fields.map((f) => {
                if (f.type === "float") {
                  return (
                    <Input
                      key={f.name}
                      inputMode="decimal"
                      placeholder={f.label}
                      aria-label={f.label}
                      value={typeof it.values[f.name] === "string" ? (it.values[f.name] as string) : ""}
                      onChange={(v) => setValue(idx, f.name, v === "" ? undefined : v)}
                      style={{ width: 92 }}
                    />
                  );
                }
                if (f.type === "enum") {
                  return (
                    <Selector
                      key={f.name}
                      options={(f.values ?? []).map((v) => ({ label: v, value: v }))}
                      value={typeof it.values[f.name] === "string" ? [it.values[f.name] as string] : []}
                      onChange={(v) => setValue(idx, f.name, v[v.length - 1])}
                    />
                  );
                }
                return (
                  <Switch
                    key={f.name}
                    checked={it.values[f.name] === true}
                    onChange={(v) => setValue(idx, f.name, v)}
                    checkedText={f.label}
                    uncheckedText={f.label}
                  />
                );
              })}
              <Button
                size="mini"
                fill="none"
                color="danger"
                aria-label="删除条件"
                onClick={() => setDrafts(items.filter((_, i) => i !== idx))}
              >
                ✕
              </Button>
            </div>
          ))}
          <div style={{ display: "flex", gap: 8, alignItems: "center" }}>
            <Button
              size="mini"
              color="primary"
              fill="outline"
              disabled={items.length >= (meta.data.groups?.max_items ?? 10) || !types[0]}
              onClick={() => types[0] && setDrafts([...items, { meta: types[0], values: {} }])}
            >
              + 条件
            </Button>
            {items.length > 1 && (
              <Radio.Group value={joiner} onChange={(v) => setJoiner(v as GroupKey)}>
                <Radio value="all" style={{ "--font-size": "13px" }}>
                  且
                </Radio>
                <Radio value="any" style={{ "--font-size": "13px" }}>
                  或
                </Radio>
              </Radio.Group>
            )}
          </div>
        </div>
      )}
      <Button block color="primary" loading={screen.isPending} disabled={!meta.data} onClick={run}>
        立即选股
      </Button>

      {result && (
        <>
          <div className="cond-summary">
            条件：{describeCondition(result.condition)}
            {resultIsGroup ? "｜组合条件不支持订阅" : ""}
          </div>
          <List>
            {result.symbols.map((r) => (
              <List.Item
                key={r.symbol}
                extra={
                  <Button
                    size="mini"
                    color="primary"
                    fill="outline"
                    disabled={resultIsGroup}
                    loading={createRule.isPending && createRule.variables?.symbol === r.symbol}
                    onClick={() => subscribe(r.symbol)}
                  >
                    订阅
                  </Button>
                }
                description={
                  <>
                    价 {fmtPrice(r.last)}｜涨跌 <PctText value={r.pct} />
                    ｜量 {fmtVol(r.volume)}
                  </>
                }
              >
                {r.symbol}
              </List.Item>
            ))}
          </List>
          {result.symbols.length === 0 && <div className="empty-hint">没有匹配的标的</div>}
        </>
      )}

      <Picker
        visible={pickerIdx !== null}
        onClose={() => setPickerIdx(null)}
        value={pickerIdx !== null && items[pickerIdx] ? [items[pickerIdx].meta.type] : []}
        columns={typeColumns}
        onConfirm={(val) => {
          const tm = types.find((x) => x.type === val[0]);
          if (pickerIdx !== null && tm) patch(pickerIdx, { meta: tm, values: {} });
          setPickerIdx(null);
        }}
      />
    </div>
  );
}
