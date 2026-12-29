import { SCREENER_TEMPLATES, type ScreenerTemplate } from "@hq/shared";
import { Button, Input, NoticeBar, Tag } from "antd-mobile";

const QUICK_PROMPTS = ["涨幅超过3%且成交额大于1亿", "排除ST，只要主板", "叠加均线多头排列", "按成交额排序"];

interface ScreenerToolbarProps {
  hasCondition: boolean;
  nl: string;
  onNlChange: (v: string) => void;
  chatPending: boolean;
  canUndo: boolean;
  turns: readonly string[];
  explain: string | null;
  onDismissExplain: () => void;
  onSendChat: (text?: string) => void;
  onApplyTemplate: (t: ScreenerTemplate) => void;
  onUndo: () => void;
  onReset: () => void;
}

/** 选股顶部工具栏：策略模板快选、撤回上一轮、AI 多轮输入框与对话轨迹。 */
export function ScreenerToolbar({
  hasCondition,
  nl,
  onNlChange,
  chatPending,
  canUndo,
  turns,
  explain,
  onDismissExplain,
  onSendChat,
  onApplyTemplate,
  onUndo,
  onReset,
}: ScreenerToolbarProps) {
  return (
    <>
      <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", marginBottom: 4 }}>
        <span style={{ fontSize: 12, color: "#666" }}>精选策略模板</span>
        <Button size="mini" fill="outline" disabled={!canUndo} onClick={onUndo}>
          撤回上一轮
        </Button>
      </div>
      <div style={{ display: "flex", gap: 6, overflowX: "auto", paddingBottom: 4, marginBottom: 8 }}>
        {SCREENER_TEMPLATES.map((t) => (
          <Tag
            key={t.id}
            color="primary"
            fill="outline"
            style={{ flexShrink: 0, whiteSpace: "nowrap" }}
            onClick={() => onApplyTemplate(t)}
          >
            {t.name}
          </Tag>
        ))}
      </div>
      <div style={{ display: "flex", gap: 6, marginBottom: 8 }}>
        <Input
          placeholder={hasCondition ? "多轮追问：如「去掉ST」「按成交额排」" : "AI 选股/问答：如 涨幅>3%且成交额>1亿"}
          value={nl}
          onChange={onNlChange}
          onEnterPress={() => onSendChat()}
          clearable
          maxLength={500}
          style={{ flex: 1 }}
        />
        <Button
          size="small"
          color="primary"
          fill="outline"
          loading={chatPending}
          disabled={chatPending}
          onClick={() => onSendChat()}
        >
          {hasCondition ? "追问" : "AI 选股"}
        </Button>
      </div>

      <div style={{ display: "flex", gap: 6, flexWrap: "wrap", marginBottom: 8 }}>
        {QUICK_PROMPTS.map((p) => (
          <Tag key={p} color="primary" fill="outline" onClick={chatPending ? undefined : () => onSendChat(p)}>
            {p}
          </Tag>
        ))}
        {(turns.length > 0 || hasCondition) && (
          <Button size="mini" onClick={onReset}>
            新对话
          </Button>
        )}
      </div>

      {turns.length > 0 && (
        <div className="cond-summary">
          对话轨迹：
          {turns.map((t, i) => (
            // biome-ignore lint/suspicious/noArrayIndexKey: 顺序追加历史轨迹
            <Tag key={i} color="primary" fill="outline" style={{ marginLeft: 4 }}>
              {i + 1}. {t}
            </Tag>
          ))}
        </div>
      )}

      {explain && (
        <div style={{ marginBottom: 8 }}>
          <NoticeBar content={explain} color="info" wrap closeable onClose={onDismissExplain} />
        </div>
      )}
    </>
  );
}
