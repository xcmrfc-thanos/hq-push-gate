import { type AlertRule, type DryRunRuleResp, MARKETS, marketLabel, type WebhookEndpointView } from "@hq/shared";
import { useQuery } from "@tanstack/react-query";
import {
  AutoComplete,
  Button,
  Card,
  Checkbox,
  Descriptions,
  Empty,
  Form,
  InputNumber,
  Modal,
  Popconfirm,
  Radio,
  Select,
  Space,
  Switch,
  Table,
  Tag,
  Typography,
} from "antd";
import { useDeferredValue, useMemo, useState } from "react";
import { useHookEndpoints } from "@/features/hooks";
import { api } from "@/shared/api";
import { useNotify } from "@/shared/ui/notify";
import {
  useBatchToggleRules,
  useCreateRule,
  useDeleteRule,
  useDryRunRule,
  useRules,
  useUpdateRule,
  useUpdateRuleStatus,
} from "../api/rules";
import {
  buildDryRunInput,
  buildRulePayload,
  COMPOSITE_LEAF_OPTIONS,
  type CompositeLeafKind,
  describeRuleCondition,
  PCT_DIRECTION_OPTIONS,
  parseRuleToForm,
  RULE_CONDITION_OPTIONS,
  type RuleConditionKind,
  type RuleFormValues,
  toSymbolOptions,
} from "../lib/rule-condition";

type FieldPrefix = (string | number)[] | undefined;

function fieldName(prefix: FieldPrefix, name: string) {
  return prefix ? [...prefix, name] : name;
}

/** 按条件类型渲染对应参数输入（顶层与组合子条件共用）。 */
function ConditionFields({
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

function CompositeItemsEditor() {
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

function endpointLabels(ids: string[], endpoints: WebhookEndpointView[] | undefined) {
  if (ids.length === 0) return <Typography.Text type="secondary">默认渠道</Typography.Text>;
  const byId = new Map((endpoints ?? []).map((ep) => [ep.id, ep]));
  return (
    <Space size={4} wrap>
      {ids.map((id) => (
        <Tag key={id} color="geekblue">
          {byId.get(id)?.name ?? id}
        </Tag>
      ))}
    </Space>
  );
}

export function RulesPage() {
  const [form] = Form.useForm<RuleFormValues>();
  const notify = useNotify();
  const rules = useRules();
  const endpoints = useHookEndpoints();
  const create = useCreateRule();
  const update = useUpdateRule();
  const updateStatus = useUpdateRuleStatus();
  const remove = useDeleteRule();
  const batchToggle = useBatchToggleRules();
  const dryRun = useDryRunRule();
  const [editing, setEditing] = useState<AlertRule | null>(null);
  const [selectedRowKeys, setSelectedRowKeys] = useState<string[]>([]);
  const [dryRunTarget, setDryRunTarget] = useState<AlertRule | null>(null);
  const [dryRunResult, setDryRunResult] = useState<DryRunRuleResp | null>(null);
  const [symbolKeyword, setSymbolKeyword] = useState("");
  const deferredKeyword = useDeferredValue(symbolKeyword.trim());
  const kind = Form.useWatch("kind", form);
  const market = Form.useWatch("market", form) ?? "A_SHARE";

  const symbolSearch = useQuery({
    queryKey: ["quote", "search", market, deferredKeyword] as const,
    queryFn: ({ signal }) => api.searchQuotes(deferredKeyword, market, { signal }),
    enabled: deferredKeyword.length > 0,
    staleTime: 60_000,
  });
  const symbolOptions = useMemo(() => toSymbolOptions(symbolSearch.data ?? []), [symbolSearch.data]);
  const endpointOptions = useMemo(
    () =>
      (endpoints.data ?? [])
        .filter((ep) => ep.enabled !== false)
        .map((ep) => ({ value: ep.id, label: `${ep.name}（${ep.endpointType}）` })),
    [endpoints.data],
  );

  const resetForm = () => {
    setEditing(null);
    setSymbolKeyword("");
    form.resetFields();
  };

  const startEdit = (rule: AlertRule) => {
    setEditing(rule);
    setSymbolKeyword("");
    form.setFieldsValue(parseRuleToForm(rule));
  };

  const startClone = (rule: AlertRule) => {
    setEditing(null);
    setSymbolKeyword("");
    form.resetFields();
    form.setFieldsValue(parseRuleToForm(rule));
    notify.success("已克隆规则参数，修改后点击新增保存");
  };

  const startDryRun = (rule: AlertRule) => {
    setDryRunTarget(rule);
    setDryRunResult(null);
    dryRun.mutate(buildDryRunInput(rule), {
      onSuccess: (res) => setDryRunResult(res),
      onError: (e) => {
        setDryRunTarget(null);
        notify.error(e);
      },
    });
  };

  const toggleBatch = (status: number) => {
    if (selectedRowKeys.length === 0) return;
    if (selectedRowKeys.length > 50) {
      notify.warning("单次批量操作最多 50 条规则");
      return;
    }
    batchToggle.mutate(
      { ids: selectedRowKeys, status },
      {
        onSuccess: (res) => {
          notify.success(`已${status === 1 ? "启用" : "暂停"} ${res.updated} 条规则`);
          setSelectedRowKeys([]);
        },
        onError: (e) => notify.error(e),
      },
    );
  };

  const onSubmit = (v: RuleFormValues) => {
    const payload = buildRulePayload(v, editing);
    if (editing?.id) {
      update.mutate(
        { id: editing.id, rule: payload },
        {
          onSuccess: () => {
            notify.success("规则已更新（经 outbox 广播到 Flink）");
            resetForm();
          },
          onError: (e) => notify.error(e),
        },
      );
      return;
    }
    create.mutate(payload, {
      onSuccess: () => {
        notify.success("规则已创建（经 outbox 广播到 Flink）");
        resetForm();
      },
      onError: (e) => notify.error(e),
    });
  };

  const saving = create.isPending || update.isPending;

  return (
    <Card
      title={editing ? `编辑预警规则${editing.symbol ? ` · ${editing.symbol}` : ""}` : "预警规则"}
      extra={
        editing && (
          <Button size="small" onClick={resetForm}>
            取消编辑
          </Button>
        )
      }
    >
      <Form<RuleFormValues>
        form={form}
        layout="inline"
        onFinish={onSubmit}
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
            onSearch={setSymbolKeyword}
            onChange={(v: string) => {
              if (typeof v === "string") setSymbolKeyword(v.trim());
            }}
            filterOption={false}
            notFoundContent={symbolSearch.isFetching ? "搜索中..." : undefined}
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
            loading={endpoints.isLoading}
            optionFilterProp="label"
            aria-label="绑定多端点"
          />
        </Form.Item>
        <Button type="primary" htmlType="submit" loading={saving}>
          {editing ? "保存修改" : "新增"}
        </Button>
      </Form>

      <Space style={{ marginBottom: 8 }} wrap>
        <Button disabled={selectedRowKeys.length === 0} loading={batchToggle.isPending} onClick={() => toggleBatch(1)}>
          批量启用
        </Button>
        <Button disabled={selectedRowKeys.length === 0} loading={batchToggle.isPending} onClick={() => toggleBatch(0)}>
          批量暂停
        </Button>
        <Typography.Text type="secondary">已选 {selectedRowKeys.length} 条</Typography.Text>
      </Space>

      <Table<AlertRule>
        rowKey="id"
        rowSelection={{
          selectedRowKeys,
          onChange: (keys) => setSelectedRowKeys(keys.map((k) => String(k))),
        }}
        size="middle"
        loading={rules.isPending}
        pagination={{
          pageSize: 8,
          showSizeChanger: true,
          pageSizeOptions: [8, 16, 32],
          showTotal: (total) => `共 ${total} 条规则`,
        }}
        locale={{
          emptyText: rules.isError ? (
            <Empty description="规则加载失败">
              <Button onClick={() => void rules.refetch()}>重试</Button>
            </Empty>
          ) : (
            <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="还没有规则，用上方表单创建第一条预警" />
          ),
        }}
        dataSource={rules.data ?? []}
        columns={[
          { title: "市场", dataIndex: "market", render: (m: string) => marketLabel(m) },
          { title: "代码", dataIndex: "symbol" },
          {
            title: "类型",
            dataIndex: "ruleType",
            render: (t: string) => RULE_CONDITION_OPTIONS.find((x) => x.value === t)?.label ?? t,
          },
          {
            title: "条件",
            dataIndex: "condition",
            ellipsis: true,
            render: (_: string, r) => describeRuleCondition(r),
          },
          {
            title: "绑定端点",
            dataIndex: "endpointIdsJson",
            width: 180,
            render: (_: string, r) => {
              const formValue = parseRuleToForm(r);
              return endpointLabels(formValue.endpointIds ?? [], endpoints.data);
            },
          },
          { title: "冷却(秒)", dataIndex: "cooldownSec" },
          { title: "版本", dataIndex: "version" },
          {
            title: "启用",
            dataIndex: "status",
            render: (s: number, r) => (
              <Switch
                checked={s === 1}
                loading={updateStatus.isPending && updateStatus.variables?.id === r.id}
                onChange={(enabled) =>
                  r.id != null && updateStatus.mutate({ id: r.id, enabled }, { onError: (e) => notify.error(e) })
                }
                aria-label="启用规则"
              />
            ),
          },
          {
            title: "操作",
            width: 320,
            render: (_, r) => (
              <Space size={4} wrap>
                <Button size="small" onClick={() => startEdit(r)}>
                  编辑
                </Button>
                <Button size="small" onClick={() => startClone(r)}>
                  克隆
                </Button>
                <Button
                  size="small"
                  loading={dryRun.isPending && dryRunTarget?.id === r.id}
                  onClick={() => startDryRun(r)}
                >
                  试跑 Dry-Run
                </Button>
                <Popconfirm
                  title="删除该规则？"
                  okButtonProps={{ danger: true }}
                  onConfirm={() =>
                    r.id != null
                      ? remove.mutateAsync(r.id).then(
                          () => notify.success("规则已删除"),
                          (e) => notify.error(e),
                        )
                      : undefined
                  }
                >
                  <Button danger size="small">
                    删除
                  </Button>
                </Popconfirm>
              </Space>
            ),
          },
        ]}
      />

      <Modal
        title={`规则试跑 · ${dryRunTarget?.symbol ?? ""}`}
        open={dryRunTarget !== null}
        onCancel={() => setDryRunTarget(null)}
        footer={<Button onClick={() => setDryRunTarget(null)}>关闭</Button>}
      >
        {dryRunTarget && (
          <Space orientation="vertical" style={{ width: "100%" }}>
            <Descriptions size="small" column={1} bordered>
              <Descriptions.Item label="规则条件">{describeRuleCondition(dryRunTarget)}</Descriptions.Item>
              <Descriptions.Item label="是否立即命中">
                {dryRunResult ? (
                  <Tag color={dryRunResult.matched ? "green" : "default"}>
                    {dryRunResult.matched ? "立即命中" : "未命中"}
                  </Tag>
                ) : (
                  "试跑中..."
                )}
              </Descriptions.Item>
            </Descriptions>
            {dryRunResult && (
              <Descriptions size="small" column={2} bordered title="当前实时快照 vs 阈值">
                <Descriptions.Item label="当前价">{dryRunResult.currentPrice}</Descriptions.Item>
                <Descriptions.Item label="当前涨跌幅">{dryRunResult.currentPct}%</Descriptions.Item>
                <Descriptions.Item label="当前成交量">{dryRunResult.currentVolume}</Descriptions.Item>
                <Descriptions.Item label="当前成交额">{dryRunResult.currentAmount}</Descriptions.Item>
                <Descriptions.Item label="评估原因" span={2}>
                  {dryRunResult.reason || "-"}
                </Descriptions.Item>
              </Descriptions>
            )}
          </Space>
        )}
      </Modal>
    </Card>
  );
}
