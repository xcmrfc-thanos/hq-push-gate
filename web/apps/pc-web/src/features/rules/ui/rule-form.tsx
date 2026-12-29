import { MARKETS, marketLabel } from "@hq/shared";
import { AutoComplete, Button, Form, type FormInstance, InputNumber, Radio, Select, Space } from "antd";
import {
  RULE_CONDITION_OPTIONS,
  type RuleConditionKind,
  type RuleFormValues,
  type SymbolOption,
} from "../lib/rule-condition";
import { CompositeItemsEditor, ConditionFields } from "./condition-fields";

export interface RuleFormProps {
  form: FormInstance<RuleFormValues>;
  kind: RuleConditionKind | undefined;
  editing: boolean;
  saving: boolean;
  symbolOptions: SymbolOption[];
  symbolSearching: boolean;
  onSymbolKeywordChange: (keyword: string) => void;
  endpointOptions: Array<{ value: string; label: string }>;
  endpointsLoading: boolean;
  onFinish: (values: RuleFormValues) => void;
}

/** 预警规则创建/编辑表单条。 */
export function RuleForm({
  form,
  kind,
  editing,
  saving,
  symbolOptions,
  symbolSearching,
  onSymbolKeywordChange,
  endpointOptions,
  endpointsLoading,
  onFinish,
}: RuleFormProps) {
  return (
    <Form<RuleFormValues>
      form={form}
      layout="inline"
      onFinish={onFinish}
      style={{ marginBottom: 16, rowGap: 8 }}
      initialValues={{
        market: "A_SHARE",
        kind: "PRICE_ABOVE",
        direction: "both",
        compositeMode: "all",
        cooldownSec: 60,
      }}
    >
      <Form.Item name="market" rules={[{ required: true }]}>
        <Select style={{ width: 100 }} options={MARKETS.map((m) => ({ value: m, label: marketLabel(m) }))} />
      </Form.Item>
      <Form.Item
        name="symbol"
        rules={[{ required: true, whitespace: true, message: "请输入或选择股票代码" }]}
        normalize={(v: string | undefined) => (typeof v === "string" ? v.trim().toUpperCase() : v)}
      >
        <AutoComplete
          style={{ width: 170 }}
          placeholder="输入代码/名称搜索"
          allowClear
          options={symbolOptions}
          onSearch={onSymbolKeywordChange}
          onChange={(v: string) => {
            if (typeof v === "string") onSymbolKeywordChange(v.trim());
          }}
          filterOption={false}
          notFoundContent={symbolSearching ? "搜索中..." : undefined}
        />
      </Form.Item>
      <Form.Item name="kind" rules={[{ required: true }]}>
        <Select style={{ width: 165 }} options={RULE_CONDITION_OPTIONS} aria-label="规则条件类型" />
      </Form.Item>
      <Form.Item noStyle shouldUpdate={(a, b) => a.kind !== b.kind}>
        {({ getFieldValue }) =>
          getFieldValue("kind") === "COMPOSITE" ? (
            <Form.Item label="组合方式" style={{ marginBottom: 8 }}>
              <Space orientation="vertical" size={4} style={{ width: "100%" }}>
                <Form.Item name="compositeMode" noStyle initialValue="all">
                  <Radio.Group
                    optionType="button"
                    buttonStyle="solid"
                    options={[
                      { value: "all", label: "满足全部（且）" },
                      { value: "any", label: "满足任一（或）" },
                    ]}
                  />
                </Form.Item>
                <CompositeItemsEditor />
              </Space>
            </Form.Item>
          ) : (
            <ConditionFields kind={kind} />
          )
        }
      </Form.Item>
      <Form.Item name="cooldownSec">
        <InputNumber placeholder="冷却(秒)" min={0} style={{ width: 110 }} />
      </Form.Item>
      <Form.Item name="endpointIds" style={{ minWidth: 220 }}>
        <Select
          mode="multiple"
          allowClear
          placeholder="绑定 Hook 端点（可选多选）"
          options={endpointOptions}
          loading={endpointsLoading}
          optionFilterProp="label"
          aria-label="绑定多端点"
        />
      </Form.Item>
      <Button type="primary" htmlType="submit" loading={saving}>
        {editing ? "保存修改" : "新增"}
      </Button>
    </Form>
  );
}
