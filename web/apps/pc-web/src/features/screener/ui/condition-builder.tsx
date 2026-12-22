import {
  type AIMeta,
  type AITypeMeta,
  type CondNode,
  type GroupKey,
  groupChildren,
  groupKey,
  groupLimits,
  isGroupNode,
} from "@hq/shared";
import { Button, Card, InputNumber, Popconfirm, Radio, Select, Space, Switch, Typography } from "antd";
import { coerceEnumSelection, floatFieldBounds, toEnumSelectValue } from "../lib/condition-fields";

/** 条件编排器（B29）：受限积木画布——块类型/字段/边界全部由 /ai/meta 白名单驱动，
 * 编译产物 = schema v2 条件 JSON（查询直查 + 订阅映射共用）。深度/单组上限取 meta.groups。 */

function defaultLeaf(meta: AIMeta): CondNode {
  return { type: meta.query_types[0]?.type };
}

interface NodeProps {
  meta: AIMeta;
  node: CondNode;
  onChange: (n: CondNode) => void;
  onRemove?: () => void;
  depth: number;
}

function LeafEditor({ meta, node, onChange }: Omit<NodeProps, "depth" | "onRemove">) {
  const tm: AITypeMeta | undefined = meta.query_types.find((t) => t.type === node.type);
  const setField = (name: string, v: unknown) => {
    const next = { ...node };
    if (v === undefined || v === "" || v === false) delete next[name];
    else next[name] = v;
    onChange(next);
  };
  return (
    <Space wrap size={4}>
      <Select
        size="small"
        style={{ width: 150 }}
        value={node.type as string | undefined}
        onChange={(t) => onChange({ type: t })}
        options={meta.query_types.map((t) => ({ value: t.type, label: t.label }))}
        aria-label="条件类型"
      />
      {tm?.fields.map((f) => {
        if (f.type === "float") {
          const bounds = floatFieldBounds(node.type, f.name, f);
          return (
            <InputNumber
              key={f.name}
              size="small"
              style={{ width: 120 }}
              placeholder={f.label}
              aria-label={f.label}
              value={(node[f.name] as number | undefined) ?? null}
              min={bounds.min}
              max={bounds.max}
              precision={bounds.precision}
              onChange={(v) => setField(f.name, typeof v === "number" ? v : undefined)}
            />
          );
        }
        if (f.type === "enum") {
          return (
            <Select
              key={f.name}
              size="small"
              style={{ width: 96 }}
              placeholder={f.label}
              aria-label={f.label}
              value={toEnumSelectValue(node[f.name])}
              allowClear
              onChange={(v) => setField(f.name, v === undefined ? undefined : coerceEnumSelection(f.values, v))}
              options={(f.values ?? []).map((v) => ({ value: v, label: v }))}
            />
          );
        }
        if (f.type === "bool") {
          return (
            <Switch
              key={f.name}
              size="small"
              checkedChildren={f.label}
              unCheckedChildren={f.label}
              checked={node[f.name] === true}
              onChange={(v) => setField(f.name, v || undefined)}
            />
          );
        }
        return null;
      })}
    </Space>
  );
}

function GroupEditor({ meta, node, onChange, onRemove, depth }: NodeProps) {
  const { maxDepth, maxItems } = groupLimits(meta);
  const key = groupKey(node);
  const children = groupChildren(node);
  const setChildren = (list: CondNode[]) => onChange({ [key]: list });
  const full = children.length >= maxItems;

  return (
    <Card
      size="small"
      className={depth > 1 ? "cond-group-nested" : undefined}
      title={
        <Space>
          <Typography.Text type="secondary" style={{ fontSize: 12 }}>
            条件组
          </Typography.Text>
          <Radio.Group
            size="small"
            value={key}
            onChange={(e) => onChange({ [e.target.value as GroupKey]: children })}
            options={[
              { value: "all", label: "满足全部（且）" },
              { value: "any", label: "满足任一（或）" },
            ]}
            optionType="button"
            buttonStyle="solid"
          />
        </Space>
      }
      extra={
        onRemove && (
          <Popconfirm title="删除该条件组？" okButtonProps={{ danger: true }} onConfirm={onRemove}>
            <Button size="small" danger type="text">
              删除组
            </Button>
          </Popconfirm>
        )
      }
    >
      <Space orientation="vertical" size={6} style={{ width: "100%" }}>
        {children.map((child, i) => {
          const patchAt = (n: CondNode) => setChildren(children.map((c, j) => (j === i ? n : c)));
          const removeAt = () => setChildren(children.filter((_, j) => j !== i));
          const move = (delta: number) => {
            const j = i + delta;
            if (j < 0 || j >= children.length) return;
            const list = [...children];
            [list[i], list[j]] = [list[j] as CondNode, list[i] as CondNode];
            setChildren(list);
          };
          return isGroupNode(child) ? (
            // biome-ignore lint/suspicious/noArrayIndexKey: 条件节点为纯 JSON（无稳定 id），输入均受控
            <GroupEditor key={i} meta={meta} node={child} depth={depth + 1} onChange={patchAt} onRemove={removeAt} />
          ) : (
            // biome-ignore lint/suspicious/noArrayIndexKey: 同上
            <Space key={i} size={4} style={{ display: "flex" }}>
              <LeafEditor meta={meta} node={child} onChange={patchAt} />
              <Space size={0}>
                <Button size="small" type="text" disabled={i === 0} onClick={() => move(-1)} aria-label="上移">
                  ↑
                </Button>
                <Button
                  size="small"
                  type="text"
                  disabled={i === children.length - 1}
                  onClick={() => move(1)}
                  aria-label="下移"
                >
                  ↓
                </Button>
              </Space>
              <Button size="small" type="text" danger onClick={removeAt} aria-label="删除条件">
                ✕
              </Button>
            </Space>
          );
        })}
        <Space size={4}>
          <Button
            size="small"
            type="dashed"
            disabled={full}
            onClick={() => setChildren([...children, defaultLeaf(meta)])}
          >
            + 条件
          </Button>
          {depth < maxDepth && (
            <Button
              size="small"
              type="dashed"
              disabled={full}
              onClick={() => setChildren([...children, { all: [defaultLeaf(meta)] }])}
            >
              + 子组合
            </Button>
          )}
        </Space>
      </Space>
    </Card>
  );
}

export function ConditionBuilder({
  meta,
  value,
  onChange,
  onClear,
}: {
  meta: AIMeta;
  value: CondNode | null;
  onChange: (v: CondNode) => void;
  onClear: () => void;
}) {
  if (value === null) {
    return (
      <Space>
        <Button type="dashed" onClick={() => onChange(defaultLeaf(meta))}>
          + 添加条件
        </Button>
        <Button type="dashed" onClick={() => onChange({ all: [defaultLeaf(meta)] })}>
          + 条件组
        </Button>
      </Space>
    );
  }
  if (isGroupNode(value)) {
    return <GroupEditor meta={meta} node={value} onChange={onChange} onRemove={onClear} depth={1} />;
  }
  return (
    <Space orientation="vertical" size={6} style={{ width: "100%" }}>
      <LeafEditor meta={meta} node={value} onChange={onChange} />
      <Space size={4}>
        <Button size="small" type="dashed" onClick={() => onChange({ all: [value] })}>
          转为条件组（可叠加）
        </Button>
        <Popconfirm title="清空条件？" okButtonProps={{ danger: true }} onConfirm={onClear}>
          <Button size="small" danger type="text">
            清空
          </Button>
        </Popconfirm>
      </Space>
    </Space>
  );
}
