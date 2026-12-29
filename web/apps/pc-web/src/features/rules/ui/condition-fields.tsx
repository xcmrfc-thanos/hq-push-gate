import { Button, Checkbox, Form, InputNumber, Select, Space } from "antd";
import {
  COMPOSITE_LEAF_OPTIONS,
  type CompositeLeafKind,
  PCT_DIRECTION_OPTIONS,
  type RuleConditionKind,
} from "../lib/rule-condition";

type FieldPrefix = (string | number)[] | undefined;

function fieldName(prefix: FieldPrefix, name: string) {
  return prefix ? [...prefix, name] : name;
}

/** 按条件类型渲染参数输入项（顶层与组合子条件共用）。 */
export function ConditionFields({
  prefix,
  kind,
}: {
  prefix?: FieldPrefix;
  kind: RuleConditionKind | CompositeLeafKind | undefined;
}) {
  switch (kind) {
    case "PRICE_ABOVE":
    case "PRICE_BELOW":
      return (
        <Form.Item name={fieldName(prefix, "threshold")} rules={[{ required: true, message: "请输入价格阈值" }]}>
          <InputNumber placeholder="价格阈值" min={0} style={{ width: 130 }} />
        </Form.Item>
      );
    case "PRICE_RANGE":
      return (
        <>
          <Form.Item name={fieldName(prefix, "low")} rules={[{ required: true, message: "下限" }]}>
            <InputNumber placeholder="下限" min={0} style={{ width: 110 }} />
          </Form.Item>
          <Form.Item
            name={fieldName(prefix, "high")}
            dependencies={[fieldName(prefix, "low")]}
            rules={[
              { required: true, message: "上限" },
              ({ getFieldValue }) => ({
                validator: (_, v) => {
                  const low = getFieldValue(fieldName(prefix, "low"));
                  return v == null || low == null || v > low
                    ? Promise.resolve()
                    : Promise.reject(new Error("上限需大于下限"));
                },
              }),
            ]}
          >
            <InputNumber placeholder="上限" min={0} style={{ width: 110 }} />
          </Form.Item>
        </>
      );
    case "PCT_CHANGE":
      return (
        <>
          <Form.Item
            name={fieldName(prefix, "threshold")}
            rules={[
              { required: true, message: "请输入涨跌幅阈值" },
              {
                validator: (_, v) =>
                  v == null || (v !== 0 && Math.abs(v) <= 100)
                    ? Promise.resolve()
                    : Promise.reject(new Error("阈值需在 -100~100 且不为 0")),
              },
            ]}
          >
            <InputNumber placeholder="涨跌幅阈值(%)" min={-100} max={100} style={{ width: 140 }} />
          </Form.Item>
          <Form.Item name={fieldName(prefix, "direction")} initialValue={prefix ? undefined : "both"}>
            <Select
              placeholder="方向"
              allowClear={!!prefix}
              style={{ width: 96 }}
              options={PCT_DIRECTION_OPTIONS}
              aria-label="涨跌方向"
            />
          </Form.Item>
        </>
      );
    case "VOLUME_ABOVE":
    case "VOLUME_BELOW":
      return (
        <Form.Item name={fieldName(prefix, "value")} rules={[{ required: true, message: "请输入成交量阈值" }]}>
          <InputNumber placeholder="成交量阈值" min={0} style={{ width: 150 }} />
        </Form.Item>
      );
    case "AMOUNT_ABOVE":
      return (
        <Form.Item name={fieldName(prefix, "value")} rules={[{ required: true, message: "请输入成交额阈值" }]}>
          <InputNumber placeholder="成交额阈值(元)" min={0} style={{ width: 160 }} />
        </Form.Item>
      );
    case "PCT_RANGE":
      return (
        <>
          <Form.Item name={fieldName(prefix, "lowPct")} rules={[{ required: true, message: "最低涨跌幅" }]}>
            <InputNumber placeholder="最低%" min={-100} max={100} style={{ width: 100 }} />
          </Form.Item>
          <Form.Item
            name={fieldName(prefix, "highPct")}
            dependencies={[fieldName(prefix, "lowPct")]}
            rules={[
              { required: true, message: "最高涨跌幅" },
              ({ getFieldValue }) => ({
                validator: (_, v) => {
                  const low = getFieldValue(fieldName(prefix, "lowPct"));
                  return v == null || low == null || v > low
                    ? Promise.resolve()
                    : Promise.reject(new Error("最高需大于最低"));
                },
              }),
            ]}
          >
            <InputNumber placeholder="最高%" min={-100} max={100} style={{ width: 100 }} />
          </Form.Item>
          <Form.Item name={fieldName(prefix, "direction")}>
            <Select
              placeholder="方向"
              allowClear
              style={{ width: 96 }}
              options={PCT_DIRECTION_OPTIONS}
              aria-label="区间方向"
            />
          </Form.Item>
        </>
      );
    case "AMPLITUDE_ABOVE":
      return (
        <Form.Item
          name={fieldName(prefix, "threshold")}
          rules={[
            { required: true, message: "请输入振幅阈值" },
            {
              validator: (_, v) =>
                v == null || (v > 0 && v <= 100)
                  ? Promise.resolve()
                  : Promise.reject(new Error("振幅阈值需在 (0, 100] 内")),
            },
          ]}
        >
          <InputNumber placeholder="振幅阈值(%)" min={0} max={100} style={{ width: 140 }} />
        </Form.Item>
      );
    case "LIMIT_UP":
      return (
        <>
          <Form.Item
            name={fieldName(prefix, "threshold")}
            rules={[
              {
                validator: (_, v) =>
                  v == null || (v > 0 && v <= 100)
                    ? Promise.resolve()
                    : Promise.reject(new Error("涨停阈值需在 (0, 100] 内")),
              },
            ]}
          >
            <InputNumber placeholder="涨停阈值(%) 默认 9.8" min={0} max={100} style={{ width: 170 }} />
          </Form.Item>
          <Form.Item name={fieldName(prefix, "st")} valuePropName="checked" style={{ marginBottom: 0 }}>
            <Checkbox>ST（5% 涨停）</Checkbox>
          </Form.Item>
        </>
      );
    default:
      return null;
  }
}

/** 组合条件子项列表编辑器（支持振幅与涨停等全部实时叶子条件）。 */
export function CompositeItemsEditor() {
  return (
    <Form.List name="compositeItems">
      {(fields, { add, remove }) => (
        <Space orientation="vertical" size={6} style={{ width: "100%" }}>
          {fields.map((field) => (
            <Space key={field.key} wrap size={4} align="start">
              <Form.Item
                name={[field.name, "kind"]}
                rules={[{ required: true, message: "选择子条件" }]}
                style={{ marginBottom: 0 }}
              >
                <Select style={{ width: 140 }} options={COMPOSITE_LEAF_OPTIONS} aria-label="子条件类型" />
              </Form.Item>
              <Form.Item
                noStyle
                shouldUpdate={(a, b) => a.compositeItems?.[field.name]?.kind !== b.compositeItems?.[field.name]?.kind}
              >
                {({ getFieldValue }) => (
                  <ConditionFields
                    prefix={["compositeItems", field.name]}
                    kind={getFieldValue(["compositeItems", field.name, "kind"]) as CompositeLeafKind | undefined}
                  />
                )}
              </Form.Item>
              <Button size="small" danger type="text" onClick={() => remove(field.name)}>
                删除
              </Button>
            </Space>
          ))}
          <Button size="small" type="dashed" onClick={() => add({ kind: "PRICE_ABOVE" })}>
            + 组合子条件
          </Button>
        </Space>
      )}
    </Form.List>
  );
}
