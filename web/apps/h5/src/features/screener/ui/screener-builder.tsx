import type { AITypeMeta, GroupKey } from "@hq/shared";
import { Button, Card, Input, Picker, Radio, Selector, Switch } from "antd-mobile";
import type { ComponentProps } from "react";
import type { LeafDraft } from "../lib/compile";

interface ScreenerBuilderProps {
  ready: boolean;
  types: readonly AITypeMeta[];
  maxItems: number;
  items: LeafDraft[];
  joiner: GroupKey;
  onJoinerChange: (next: GroupKey) => void;
  pickerIdx: number | null;
  onPickerOpen: (idx: number) => void;
  onPickerClose: () => void;
  onPatchDraft: (idx: number, next: Partial<LeafDraft>) => void;
  onSetDraftValue: (idx: number, name: string, value: string | boolean | undefined) => void;
  onSetDrafts: (next: LeafDraft[]) => void;
  loading: boolean;
  onRun: () => void;
}

/** 选股积木条件编辑器：移动端单层条件列表、且/或连接与条件类型选择器。 */
export function ScreenerBuilder({
  ready,
  types,
  maxItems,
  items,
  joiner,
  onJoinerChange,
  pickerIdx,
  onPickerOpen,
  onPickerClose,
  onPatchDraft,
  onSetDraftValue,
  onSetDrafts,
  loading,
  onRun,
}: ScreenerBuilderProps) {
  const typeColumns: ComponentProps<typeof Picker>["columns"] = [types.map((t) => ({ label: t.label, value: t.type }))];

  return (
    <>
      {ready && (
        <Card title="积木条件（可选微调）" style={{ marginBottom: 10 }}>
          {items.map((it, idx) => (
            // biome-ignore lint/suspicious/noArrayIndexKey: 草稿行无稳定 id，输入均受控
            <div key={idx} className="cond-row">
              <Button size="mini" fill="outline" onClick={() => onPickerOpen(idx)}>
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
                      onChange={(v) => onSetDraftValue(idx, f.name, v === "" ? undefined : v)}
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
                      onChange={(v) => onSetDraftValue(idx, f.name, v[v.length - 1])}
                    />
                  );
                }
                return (
                  <Switch
                    key={f.name}
                    checked={it.values[f.name] === true}
                    onChange={(v) => onSetDraftValue(idx, f.name, v)}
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
                onClick={() => onSetDrafts(items.filter((_, i) => i !== idx))}
              >
                ✕
              </Button>
            </div>
          ))}
          <div style={{ display: "flex", gap: 8, alignItems: "center", flexWrap: "wrap" }}>
            <Button
              size="mini"
              color="primary"
              fill="outline"
              disabled={items.length >= maxItems || !types[0]}
              onClick={() => types[0] && onSetDrafts([...items, { meta: types[0], values: {} }])}
            >
              + 条件
            </Button>
            {items.length > 1 && (
              <Radio.Group value={joiner} onChange={(v) => onJoinerChange(v as GroupKey)}>
                <Radio value="all" style={{ "--font-size": "13px" }}>
                  且
                </Radio>
                <Radio value="any" style={{ "--font-size": "13px" }}>
                  或
                </Radio>
              </Radio.Group>
            )}
          </div>
        </Card>
      )}

      <Button block color="primary" loading={loading} disabled={!ready} onClick={onRun}>
        立即选股
      </Button>

      <Picker
        visible={pickerIdx !== null}
        onClose={onPickerClose}
        value={pickerIdx !== null && items[pickerIdx] ? [items[pickerIdx].meta.type] : []}
        columns={typeColumns}
        onConfirm={(val) => {
          const tm = types.find((x) => x.type === val[0]);
          if (tm && pickerIdx !== null) onPatchDraft(pickerIdx, { meta: tm, values: {} });
          onPickerClose();
        }}
      />
    </>
  );
}
