import {
  describeCondition,
  marketLabel,
  type RadarTriggerLog,
  type StrategyRadar,
  type WebhookEndpointType,
  type WebhookEndpointView,
} from "@hq/shared";
import { errorMessage } from "@hq/web-core";
import {
  Alert,
  Button,
  Card,
  Checkbox,
  Descriptions,
  Drawer,
  Empty,
  Form,
  Input,
  InputNumber,
  Modal,
  Popconfirm,
  Select,
  Space,
  Spin,
  Switch,
  Table,
  Tabs,
  Tag,
  Typography,
} from "antd";
import { useEffect, useMemo, useState } from "react";
import { describeScreenFilters, parseScreenFilters } from "@/shared/lib/screen-filters";
import { useNotify } from "@/shared/ui/notify";
import {
  useCreateDeveloperConfig,
  useCreateHookEndpoint,
  useDeleteHookEndpoint,
  useDeleteRadar,
  useDeveloperConfig,
  useHookEndpoints,
  useMyPlan,
  useRadarLogs,
  useRadars,
  useReplayRadarLog,
  useRotateDeveloperConfig,
  useRunRadar,
  useTestDeveloperHook,
  useTestHookEndpoint,
  useToggleRadar,
  useUpdateDeveloperPush,
  useUpdateHookEndpoint,
  useUpdateRadar,
  useUpdateWebhookBindings,
} from "../api/hooks";
import {
  BATCH_WINDOW_OPTIONS,
  buildChannelDefaultOptions,
  buildEndpointFormValues,
  buildEndpointInputFromForm,
  buildEndpointUpdatePayload,
  buildHookTemplatePreview,
  buildRadarUpdateInput,
  buildWebhookBindingPayload,
  type EndpointFormValues,
  type ImBindingFormValues,
  isDeveloperConfigNotActivated,
  isWebhookBindingFieldDirty,
  parseEndpointIdsJson,
  parseRadarSymbols,
  QUIET_HOURS_DEFAULT_END,
  QUIET_HOURS_DEFAULT_START,
  QUIET_HOURS_DEFAULT_TZ,
  QUIET_HOURS_TZ_OPTIONS,
  type RadarEditFormValues,
  summarizeEndpointHealth,
  validateHttpsHookUrl,
  validateQuietHoursClock,
} from "../lib/forms";

const MARKETS_MAP = [
  { value: "A_SHARE", label: "A 股" },
  { value: "HK", label: "港股" },
  { value: "US", label: "美股" },
  { value: "CRYPTO", label: "加密货币" },
];

const CHANNEL_LABEL: Record<string, string> = {
  webhook: "Webhook",
  feishu: "飞书机器人",
  dd: "钉钉机器人",
  wecom: "企业微信",
  email: "邮件",
  sms: "短信",
};

function renderFilterTags(filtersJson?: string | null) {
  const tags = describeScreenFilters(parseScreenFilters(filtersJson)).map((item) => item.label);
  return tags.length > 0 ? (
    <Space size={4} wrap style={{ marginTop: 4 }}>
      {tags.map((t) => (
        <Tag key={t} style={{ marginInlineEnd: 0 }}>
          {t}
        </Tag>
      ))}
    </Space>
  ) : null;
}

function RadarLogsDrawer({ radar, onClose }: { radar: StrategyRadar | null; onClose: () => void }) {
  const notify = useNotify();
  const logs = useRadarLogs(radar?.id ?? null);
  const replay = useReplayRadarLog(radar?.id ?? "");

  return (
    <Drawer
      title={radar ? `投递日志 · ${radar.name}` : "投递日志"}
      open={radar !== null}
      onClose={onClose}
      size="large"
    >
      <Table<RadarTriggerLog>
        rowKey="id"
        size="small"
        loading={logs.isLoading}
        dataSource={logs.data ?? []}
        pagination={{ pageSize: 10 }}
        locale={{ emptyText: <Empty description="暂无触发与投递记录" /> }}
        columns={[
          {
            title: "触发时间",
            dataIndex: "triggeredAt",
            width: 165,
            render: (v: string) => new Date(v).toLocaleString(),
          },
          {
            title: "事件",
            dataIndex: "eventType",
            width: 105,
            render: (v: string) => <Tag color="blue">{v}</Tag>,
          },
          { title: "入池", dataIndex: "hitCount", width: 60 },
          {
            title: "命中标的",
            dataIndex: "symbolsJson",
            width: 260,
            render: (v: string, row) => {
              const symbols = parseRadarSymbols(v);
              if (symbols.length === 0) {
                return <Typography.Text type="secondary">—</Typography.Text>;
              }
              return (
                <Space size={4} wrap>
                  {symbols.map((s, i) => (
                    <Tag key={`${row.id}-${s.symbol}-${s.name ?? ""}-${s.pct ?? ""}-${i}`} color="geekblue">
                      {s.name ? `${s.symbol} ${s.name}` : s.symbol}
                      {s.pct != null ? ` ${s.pct > 0 ? "+" : ""}${s.pct.toFixed(2)}%` : ""}
                    </Tag>
                  ))}
                </Space>
              );
            },
          },
          {
            title: "通道 / 端点",
            width: 130,
            render: (_, row) => (
              <span>
                {row.endpointName
                  ? `${row.endpointName} (${row.channel})`
                  : (CHANNEL_LABEL[row.channel] ?? row.channel)}
              </span>
            ),
          },
          {
            title: "投递结果",
            render: (_, row) => (
              <Space size={4} wrap>
                <Tag color={row.delivered === 1 ? "success" : "error"}>{row.delivered === 1 ? "成功" : "失败"}</Tag>
                {row.statusCode != null && <Tag>HTTP {row.statusCode}</Tag>}
                {row.latencyMs != null && <Typography.Text type="secondary">{row.latencyMs}ms</Typography.Text>}
                {row.errorMsg && (
                  <Typography.Text type="danger" style={{ fontSize: 12 }}>
                    {row.errorMsg}
                  </Typography.Text>
                )}
              </Space>
            ),
          },
          {
            title: "操作",
            width: 85,
            render: (_, row) => (
              <Button
                size="small"
                loading={replay.isPending && replay.variables === row.id}
                onClick={() =>
                  replay.mutate(row.id, {
                    onSuccess: (r) =>
                      r.delivered
                        ? notify.success(`重放成功（HTTP ${r.statusCode ?? 200}，${r.latencyMs ?? 0}ms）`)
                        : notify.warning(`重放失败：${r.errorMsg ?? "请检查端点"}`),
                    onError: (e) => notify.error(e),
                  })
                }
              >
                重放
              </Button>
            ),
          },
        ]}
      />
    </Drawer>
  );
}

function RadarsTab() {
  const notify = useNotify();
  const radars = useRadars();
  const endpoints = useHookEndpoints();
  const toggle = useToggleRadar();
  const updateRadar = useUpdateRadar();
  const remove = useDeleteRadar();
  const run = useRunRadar();
  const [logRadar, setLogRadar] = useState<StrategyRadar | null>(null);
  const [editRadar, setEditRadar] = useState<StrategyRadar | null>(null);
  const [editForm] = Form.useForm<RadarEditFormValues>();
  const endpointNames = useMemo(() => new Map((endpoints.data ?? []).map((ep) => [ep.id, ep.name])), [endpoints.data]);
  const endpointOptions = useMemo(
    () =>
      (endpoints.data ?? [])
        .filter((ep) => ep.enabled !== false)
        .map((ep) => ({ value: ep.id, label: `${ep.name}（${ep.endpointType}）` })),
    [endpoints.data],
  );

  const openEdit = (r: StrategyRadar) => {
    setEditRadar(r);
    editForm.setFieldsValue({
      name: r.name,
      market: r.market,
      intervalSec: r.intervalSec,
      channelPrefer: r.channelPrefer,
      endpointIds: parseEndpointIdsJson(r.endpointIdsJson),
      tradingHoursOnly: r.tradingHoursOnly === 1,
      cooldownSec: r.cooldownSec,
    });
  };

  const onEditSubmit = (v: RadarEditFormValues) => {
    if (!editRadar) return;
    updateRadar.mutate(
      { id: editRadar.id, input: buildRadarUpdateInput(editRadar, v) },
      {
        onSuccess: () => {
          setEditRadar(null);
          notify.success("雷达已更新");
        },
        onError: (e) => notify.error(e),
      },
    );
  };

  const onRunNow = (r: StrategyRadar) => {
    run.mutate(r.id, {
      onSuccess: (out) => {
        if (!out.pushed) {
          notify.success(`扫描完成：当前命中 ${out.hitCount} 只标的，无新入池变动`);
          return;
        }
        if (out.delivered) {
          notify.success(
            `扫描命中 ${out.hitCount} 只（新入池 ${out.enteredCount}），Hook 推送成功（HTTP ${out.statusCode ?? 200}，${out.latencyMs ?? 0}ms）`,
          );
        } else {
          notify.warning(
            `扫描命中 ${out.hitCount} 只，Hook 推送失败（HTTP ${out.statusCode ?? "—"}）：${out.errorMsg ?? "请检查渠道配置"}`,
          );
        }
      },
      onError: (e) => notify.error(e),
    });
  };

  return (
    <>
      <Card
        title="策略雷达（动态选股池 Hook）"
        extra={
          <Button size="small" onClick={() => void radars.refetch()} loading={radars.isFetching}>
            刷新
          </Button>
        }
      >
        <Alert
          type="info"
          showIcon
          style={{ marginBottom: 12 }}
          title="在「AI 选股」工作台完成选股后，点击「保存为策略雷达」即可绑定一个或多个 Hook 端点，标的首次入池自动推送并记录投递状态。"
        />
        <Table<StrategyRadar>
          rowKey="id"
          size="small"
          loading={radars.isLoading}
          dataSource={radars.data ?? []}
          locale={{ emptyText: <Empty description="暂无策略雷达，去「AI 选股」保存一条吧" /> }}
          columns={[
            {
              title: "雷达名称",
              dataIndex: "name",
              render: (v: string, r) => (
                <div>
                  <Typography.Text strong>{v}</Typography.Text>
                  <div>
                    <Tag>{marketLabel(r.market)}</Tag>
                    <Tag color="geekblue">{CHANNEL_LABEL[r.channelPrefer] ?? r.channelPrefer}</Tag>
                    <Tag>每 {r.intervalSec}s</Tag>
                    {r.tradingHoursOnly === 1 && <Tag color="orange">仅交易时段</Tag>}
                  </div>
                  {parseEndpointIdsJson(r.endpointIdsJson).length > 0 && (
                    <div style={{ marginTop: 4 }}>
                      <Space size={4} wrap>
                        {parseEndpointIdsJson(r.endpointIdsJson).map((id) => (
                          <Tag key={id} color="geekblue">
                            端点：{endpointNames.get(id) ?? id}
                          </Tag>
                        ))}
                      </Space>
                    </div>
                  )}
                </div>
              ),
            },
            {
              title: "选股条件与过滤",
              dataIndex: "conditionJson",
              render: (v: string, r) => (
                <div>
                  <Typography.Text>{describeCondition(v)}</Typography.Text>
                  {renderFilterTags(r.filtersJson)}
                </div>
              ),
            },
            {
              title: "上次扫描",
              width: 150,
              render: (_, r) => (
                <div>
                  <div>命中 {r.lastHitCount} 只</div>
                  <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                    {r.lastRunAt ? new Date(r.lastRunAt).toLocaleString() : "尚未扫描"}
                  </Typography.Text>
                </div>
              ),
            },
            {
              title: "启用",
              width: 72,
              render: (_, r) => (
                <Switch
                  size="small"
                  checked={r.status === 1}
                  onChange={(on) =>
                    toggle.mutate(
                      { id: r.id, status: on ? 1 : 0 },
                      {
                        onSuccess: () => notify.success(on ? "雷达已启用" : "雷达已暂停"),
                        onError: (e) => notify.error(e),
                      },
                    )
                  }
                />
              ),
            },
            {
              title: "操作",
              width: 270,
              render: (_, r) => (
                <Space size={4}>
                  <Button
                    size="small"
                    type="primary"
                    ghost
                    loading={run.isPending && run.variables === r.id}
                    onClick={() => onRunNow(r)}
                  >
                    立即试跑
                  </Button>
                  <Button size="small" onClick={() => setLogRadar(r)}>
                    日志
                  </Button>
                  <Button size="small" onClick={() => openEdit(r)}>
                    编辑
                  </Button>
                  <Popconfirm
                    title="删除该策略雷达？"
                    onConfirm={() =>
                      remove.mutate(r.id, {
                        onSuccess: () => notify.success("已删除"),
                        onError: (e) => notify.error(e),
                      })
                    }
                  >
                    <Button size="small" danger>
                      删除
                    </Button>
                  </Popconfirm>
                </Space>
              ),
            },
          ]}
        />
      </Card>
      <RadarLogsDrawer radar={logRadar} onClose={() => setLogRadar(null)} />
      <Modal
        title={editRadar ? `编辑雷达 · ${editRadar.name}` : "编辑雷达"}
        open={editRadar !== null}
        onCancel={() => setEditRadar(null)}
        onOk={() => editForm.submit()}
        confirmLoading={updateRadar.isPending}
        width={520}
      >
        <Form<RadarEditFormValues> form={editForm} layout="vertical" onFinish={onEditSubmit}>
          <Form.Item
            name="name"
            label="雷达名称"
            rules={[{ required: true, whitespace: true, message: "请输入雷达名称" }]}
          >
            <Input maxLength={64} placeholder="如：放量突破策略" />
          </Form.Item>
          <Form.Item name="market" label="市场" rules={[{ required: true }]}>
            <Select options={MARKETS_MAP} />
          </Form.Item>
          <Form.Item name="intervalSec" label="扫描间隔(秒)">
            <InputNumber min={30} max={3600} style={{ width: 160 }} />
          </Form.Item>
          <Form.Item name="channelPrefer" label="默认推送通道">
            <Select
              options={[
                { value: "webhook", label: "Webhook" },
                { value: "feishu", label: "飞书机器人" },
                { value: "dd", label: "钉钉机器人" },
                { value: "wecom", label: "企业微信" },
                { value: "email", label: "邮件" },
              ]}
            />
          </Form.Item>
          <Form.Item name="endpointIds" label="绑定多端点（可选）">
            <Select
              mode="multiple"
              allowClear
              placeholder="选择绑定的 Hook 端点"
              options={endpointOptions}
              loading={endpoints.isLoading}
              optionFilterProp="label"
            />
          </Form.Item>
          <Form.Item name="cooldownSec" label="入池冷却(秒)">
            <InputNumber min={30} max={86400} style={{ width: 160 }} />
          </Form.Item>
          <Form.Item name="tradingHoursOnly" label="仅交易时段推送" valuePropName="checked">
            <Switch />
          </Form.Item>
        </Form>
      </Modal>
    </>
  );
}

function HookTemplatePreviewPanel({
  endpointType,
  templateBody,
}: {
  endpointType: WebhookEndpointType;
  templateBody?: string;
}) {
  const preview = useMemo(() => buildHookTemplatePreview(endpointType, templateBody), [endpointType, templateBody]);
  const pct = Number(preview.sample.pct);
  const kindLabel =
    preview.kind === "json"
      ? preview.jsonValid
        ? "最终 JSON"
        : "非 JSON 文本"
      : preview.kind === "feishu-card"
        ? "飞书卡片"
        : "Markdown";
  return (
    <div
      data-testid="hook-template-preview"
      style={{ border: "1px dashed #d9d9d9", borderRadius: 8, padding: 12, background: "#fafafa" }}
    >
      <Space size={6} wrap style={{ marginBottom: 8 }}>
        <Typography.Text strong>{preview.title}</Typography.Text>
        <Tag
          color={
            preview.kind === "json"
              ? preview.jsonValid
                ? "blue"
                : "orange"
              : preview.kind === "feishu-card"
                ? "cyan"
                : "purple"
          }
        >
          {kindLabel}
        </Tag>
        {preview.isDefault && <Tag>默认模板</Tag>}
      </Space>
      <Space size={4} wrap style={{ marginBottom: 8 }}>
        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
          模拟样本：
        </Typography.Text>
        <Tag color="geekblue">{String(preview.sample.name)}</Tag>
        <Tag>{String(preview.sample.symbol)}</Tag>
        <Tag>现价 {String(preview.sample.price)}</Tag>
        <Tag color={pct >= 0 ? "red" : "green"}>涨幅 {String(preview.sample.pct)}%</Tag>
      </Space>
      {preview.kind === "json" && !preview.jsonValid && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 8 }}
          title="当前模板渲染结果不是合法 JSON，Webhook 将按纯文本发送"
        />
      )}
      <pre
        style={{
          margin: 0,
          padding: 10,
          background: "#1f1f1f",
          color: "#d9d9d9",
          borderRadius: 6,
          maxHeight: 220,
          overflow: "auto",
          whiteSpace: "pre-wrap",
          wordBreak: "break-word",
          fontSize: 12,
        }}
      >
        {preview.content || "（空模板无输出）"}
      </pre>
    </div>
  );
}

function MultiEndpointsTab() {
  const notify = useNotify();
  const list = useHookEndpoints();
  const create = useCreateHookEndpoint();
  const update = useUpdateHookEndpoint();
  const remove = useDeleteHookEndpoint();
  const test = useTestHookEndpoint();
  const [editing, setEditing] = useState<WebhookEndpointView | null>(null);
  const [modalOpen, setModalOpen] = useState(false);
  const [form] = Form.useForm<EndpointFormValues>();
  const watchedEndpointType = Form.useWatch("endpointType", form) ?? "webhook";
  const watchedTemplateBody = Form.useWatch("templateBody", form) ?? "";
  const quietHoursEnabled = Form.useWatch("quietHoursEnabled", form) === true;

  const openCreate = () => {
    setEditing(null);
    form.resetFields();
    form.setFieldsValue({
      name: "",
      endpointType: "webhook",
      url: "",
      secret: "",
      clearSecret: false,
      templateBody: "",
      tradingHoursOnly: false,
      enabled: true,
      batchWindowSec: 0,
      quietHoursEnabled: false,
      quietHoursStart: QUIET_HOURS_DEFAULT_START,
      quietHoursEnd: QUIET_HOURS_DEFAULT_END,
      quietHoursTz: QUIET_HOURS_DEFAULT_TZ,
    });
    setModalOpen(true);
  };

  const openEdit = (ep: WebhookEndpointView) => {
    setEditing(ep);
    form.resetFields();
    form.setFieldsValue(buildEndpointFormValues(ep));
    setModalOpen(true);
  };

  const onFinish = (v: EndpointFormValues) => {
    const input = buildEndpointInputFromForm(v);
    if (editing) {
      update.mutate(
        { id: editing.id, input: buildEndpointUpdatePayload(input) },
        {
          onSuccess: () => {
            setModalOpen(false);
            notify.success("端点已更新");
          },
          onError: (e) => notify.error(e),
        },
      );
      return;
    }
    create.mutate(
      { ...input, secret: input.secret?.trim() ? input.secret : undefined, clearSecret: undefined },
      {
        onSuccess: () => {
          setModalOpen(false);
          notify.success("Hook 端点已创建");
        },
        onError: (e) => notify.error(e),
      },
    );
  };

  return (
    <>
      <Card
        title="多端点 Hook 与自定义模板（Webhook / 飞书 / 钉钉 / 企业微信）"
        extra={
          <Button type="primary" size="small" onClick={openCreate}>
            + 新增端点
          </Button>
        }
      >
        <Table<WebhookEndpointView>
          rowKey="id"
          size="small"
          loading={list.isLoading}
          dataSource={list.data ?? []}
          locale={{
            emptyText: <Empty description="暂无自定义端点，点击右上角新增（支持飞书/钉钉/企微/HTTPS Webhook）" />,
          }}
          columns={[
            {
              title: "名称",
              dataIndex: "name",
              render: (v: string, r) => (
                <Space size={6} wrap>
                  <Typography.Text strong>{v}</Typography.Text>
                  <Tag color="blue">{CHANNEL_LABEL[r.endpointType] ?? r.endpointType}</Tag>
                  {r.tradingHoursOnly && <Tag color="orange">仅交易时段</Tag>}
                  {!r.enabled && <Tag>已停用</Tag>}
                </Space>
              ),
            },
            { title: "目标地址", dataIndex: "url", ellipsis: true },
            {
              title: "模板",
              dataIndex: "templateBody",
              width: 110,
              render: (v: string) =>
                v ? <Tag color="purple">自定义模板</Tag> : <Typography.Text type="secondary">默认</Typography.Text>,
            },
            {
              title: "健康度",
              width: 185,
              render: (_, ep) => {
                const health = summarizeEndpointHealth(ep);
                return (
                  <Space size={4} wrap>
                    <Tag color={health.color}>{health.label}</Tag>
                    <Typography.Text
                      type={health.status === "degraded" ? "danger" : "secondary"}
                      style={{ fontSize: 12 }}
                    >
                      {health.failuresLabel}
                    </Typography.Text>
                    {health.status === "degraded" && health.lastErrorAt && (
                      <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                        最近失败 {new Date(health.lastErrorAt).toLocaleString()}
                      </Typography.Text>
                    )}
                  </Space>
                );
              },
            },
            {
              title: "操作",
              width: 245,
              render: (_, ep) => {
                const degraded = ep.healthStatus === "degraded";
                return (
                  <Space size={4}>
                    <Button
                      size="small"
                      type="primary"
                      ghost
                      loading={test.isPending && test.variables === ep.id}
                      onClick={() =>
                        test.mutate(ep.id, {
                          onSuccess: (r) =>
                            notify.success(
                              degraded
                                ? `端点已恢复健康（HTTP ${r.status_code ?? 200}，${r.latency_ms ?? 0}ms）`
                                : `端点测试通过（HTTP ${r.status_code ?? 200}，${r.latency_ms ?? 0}ms）`,
                            ),
                          onError: (e) => notify.error(e),
                        })
                      }
                    >
                      {degraded ? "测试恢复" : "测试"}
                    </Button>
                    <Button size="small" onClick={() => openEdit(ep)}>
                      编辑
                    </Button>
                    <Popconfirm
                      title="删除该端点？"
                      onConfirm={() =>
                        remove.mutate(ep.id, {
                          onSuccess: () => notify.success("已删除"),
                          onError: (e) => notify.error(e),
                        })
                      }
                    >
                      <Button size="small" danger>
                        删除
                      </Button>
                    </Popconfirm>
                  </Space>
                );
              },
            },
          ]}
        />
      </Card>

      <Modal
        title={editing ? `编辑端点 · ${editing.name}` : "新增 Hook 端点"}
        open={modalOpen}
        onCancel={() => setModalOpen(false)}
        onOk={() => form.submit()}
        confirmLoading={create.isPending || update.isPending}
        width={680}
      >
        <Form<EndpointFormValues> form={form} layout="vertical" onFinish={onFinish}>
          <Form.Item name="name" label="端点名称" rules={[{ required: true, message: "请输入端点名称" }]}>
            <Input maxLength={64} placeholder="如：主升浪飞书群 / 本地量化 Webhook" />
          </Form.Item>
          <Form.Item name="endpointType" label="端点类型" rules={[{ required: true }]}>
            <Select
              options={[
                { value: "webhook", label: "HTTPS Webhook（HMAC-SHA256 v2 签名）" },
                { value: "feishu", label: "飞书群机器人" },
                { value: "dd", label: "钉钉群机器人" },
                { value: "wecom", label: "企业微信群机器人（Markdown）" },
              ]}
            />
          </Form.Item>
          <Form.Item
            name="url"
            label="HTTPS 目标地址"
            rules={[{ required: true, pattern: /^https:\/\//, message: "必须以 https:// 开头" }]}
          >
            <Input maxLength={512} placeholder="https://..." />
          </Form.Item>
          <Form.Item name="secret" label="签名密钥（可选，服务端密文保存；编辑留空则不修改）">
            <Input.Password placeholder="Webhook HMAC Secret 或飞书/钉钉加签密钥" />
          </Form.Item>
          {editing && (
            <Form.Item
              name="clearSecret"
              label="清除密钥"
              valuePropName="checked"
              extra="勾选后保存将清除服务端已保存的签名/加签密钥"
            >
              <Checkbox>清除已保存密钥（clearSecret）</Checkbox>
            </Form.Item>
          )}
          <Form.Item
            name="templateBody"
            label="自定义消息/Payload 模板（可选）"
            extra="可用变量：{{radar_name}} {{event_type}} {{market}} {{count}} {{symbols_text}} {{first_symbol}} {{first_name}} {{first_price}} {{first_pct}} {{trigger_time}}"
          >
            <Input.TextArea
              rows={4}
              maxLength={4000}
              placeholder={"【{{radar_name}}】{{trigger_time}} 新入池 {{count}} 只：\n{{symbols_text}}"}
            />
          </Form.Item>
          <Form.Item label="Webhook 模板实时预览">
            <HookTemplatePreviewPanel endpointType={watchedEndpointType} templateBody={watchedTemplateBody} />
          </Form.Item>
          <Typography.Text strong>静默时段（Quiet Hours DND）</Typography.Text>
          <Form.Item
            name="quietHoursEnabled"
            label="启用静默时段"
            valuePropName="checked"
            extra="静默期内仅跳过该端点的外部推送，其余端点不受影响；支持跨午夜如 22:00 至次日 08:00"
          >
            <Switch />
          </Form.Item>
          {quietHoursEnabled && (
            <Space size={12} wrap align="start">
              <Form.Item
                name="quietHoursStart"
                label="静默开始时间"
                rules={[
                  {
                    validator: async (_, value?: string) => {
                      if (!form.getFieldValue("quietHoursEnabled")) return;
                      const err = validateQuietHoursClock(value);
                      if (err) throw new Error(err);
                    },
                  },
                ]}
              >
                <Input maxLength={5} placeholder="22:00" style={{ width: 120 }} />
              </Form.Item>
              <Form.Item
                name="quietHoursEnd"
                label="静默结束时间"
                rules={[
                  {
                    validator: async (_, value?: string) => {
                      if (!form.getFieldValue("quietHoursEnabled")) return;
                      const err = validateQuietHoursClock(value);
                      if (err) throw new Error(err);
                    },
                  },
                ]}
              >
                <Input maxLength={5} placeholder="08:00" style={{ width: 120 }} />
              </Form.Item>
              <Form.Item name="quietHoursTz" label="静默时区" rules={[{ required: true, message: "请选择时区" }]}>
                <Select showSearch style={{ width: 210 }} options={QUIET_HOURS_TZ_OPTIONS} />
              </Form.Item>
            </Space>
          )}
          <Form.Item
            name="batchWindowSec"
            label="短窗口聚合秒数（Batch Digest）"
            extra="窗口内发往同一端点的多条告警合并为一条推送；0 表示即时推送不聚合"
          >
            <Select style={{ width: 220 }} options={BATCH_WINDOW_OPTIONS} />
          </Form.Item>
          <Space size={24}>
            <Form.Item name="tradingHoursOnly" label="仅交易时段推送" valuePropName="checked">
              <Switch />
            </Form.Item>
            {editing && (
              <Form.Item name="enabled" label="启用状态" valuePropName="checked">
                <Switch />
              </Form.Item>
            )}
          </Space>
        </Form>
      </Modal>
    </>
  );
}

function OpenPlatformTab() {
  const notify = useNotify();
  const devCfg = useDeveloperConfig();
  const myPlan = useMyPlan();
  const createDev = useCreateDeveloperConfig();
  const rotateDev = useRotateDeveloperConfig();
  const updatePush = useUpdateDeveloperPush();
  const testHook = useTestDeveloperHook();
  const updateIM = useUpdateWebhookBindings();
  const [issuedSecret, setIssuedSecret] = useState<{ ak: string; sk: string } | null>(null);
  const [pushForm] = Form.useForm<{ pushMode: "ws" | "webhook"; hookUrl: string }>();
  const [imForm] = Form.useForm<{ feishu?: string; dingtalk?: string; channelDefault?: string }>();
  const [imDirty, setImDirty] = useState<Set<string>>(() => new Set());

  const cfg = devCfg.data;
  const plan = myPlan.data;
  const notActivated = devCfg.isError && isDeveloperConfigNotActivated(devCfg.error);
  const imOriginal: ImBindingFormValues = {
    feishu: plan?.feishuWebhook ?? "",
    dingtalk: plan?.dingtalkWebhook ?? "",
    channelDefault: plan?.channelDefault,
  };

  useEffect(() => {
    if (!cfg) return;
    pushForm.setFieldsValue({ pushMode: cfg.push_mode, hookUrl: cfg.hook_url });
  }, [cfg, pushForm]);

  useEffect(() => {
    if (!plan) return;
    imForm.setFieldsValue({
      feishu: plan.feishuWebhook ?? "",
      dingtalk: plan.dingtalkWebhook ?? "",
      channelDefault: plan.channelDefault,
    });
    setImDirty(new Set());
  }, [plan, imForm]);

  return (
    <Space orientation="vertical" size="large" style={{ width: "100%" }}>
      <Card
        title="开放平台 AK/SK 与默认开发者 Webhook"
        extra={
          cfg && (
            <Space>
              <Button
                size="small"
                type="primary"
                ghost
                loading={testHook.isPending}
                onClick={() =>
                  testHook.mutate(undefined, {
                    onSuccess: (r) =>
                      notify.success(
                        `测试事件 hook_ping 已送达（HTTP ${r.status_code ?? 200}，耗时 ${r.latency_ms ?? 0}ms）`,
                      ),
                    onError: (e) => notify.error(e),
                  })
                }
              >
                发送测试事件 (Test Ping)
              </Button>
              <Popconfirm
                title="轮换后旧 app_secret 立即失效，确认继续？"
                onConfirm={() =>
                  rotateDev.mutate(undefined, {
                    onSuccess: (r) => setIssuedSecret({ ak: r.access_key, sk: r.app_secret }),
                    onError: (e) => notify.error(e),
                  })
                }
              >
                <Button size="small" loading={rotateDev.isPending}>
                  轮换 Secret
                </Button>
              </Popconfirm>
            </Space>
          )
        }
      >
        {devCfg.isPending ? (
          <Space>
            <Spin size="small" />
            <Typography.Text type="secondary">加载开放平台配置...</Typography.Text>
          </Space>
        ) : devCfg.isError && !notActivated ? (
          <Empty description={`开放平台配置加载失败：${errorMessage(devCfg.error)}`}>
            <Button onClick={() => void devCfg.refetch()} loading={devCfg.isFetching}>
              重试
            </Button>
          </Empty>
        ) : !cfg ? (
          <Space orientation="vertical" size="middle">
            <Typography.Text strong>未开通 AK/SK</Typography.Text>
            <Typography.Text type="secondary">
              尚未创建开发者接入凭据。创建后可使用 `/open/v1/*` 开放订阅 API，并接收带 `X-Hook-Sign`（HMAC-SHA256
              v2）签名的 Webhook 推送。
            </Typography.Text>
            <Button
              type="primary"
              loading={createDev.isPending}
              onClick={() =>
                createDev.mutate(
                  { pushMode: "ws", hookUrl: "" },
                  {
                    onSuccess: (r) => setIssuedSecret({ ak: r.access_key, sk: r.app_secret }),
                    onError: (e) => notify.error(e),
                  },
                )
              }
            >
              创建接入凭据（AK/SK）
            </Button>
          </Space>
        ) : (
          <Space orientation="vertical" size="middle" style={{ width: "100%" }}>
            <Descriptions size="small" column={2} bordered>
              <Descriptions.Item label="Access Key">
                <Typography.Text copyable>{cfg.access_key}</Typography.Text>
              </Descriptions.Item>
              <Descriptions.Item label="App Secret（脱敏）">{cfg.app_secret}</Descriptions.Item>
              <Descriptions.Item label="推送模式">{cfg.push_mode}</Descriptions.Item>
              <Descriptions.Item label="Webhook URL">{cfg.hook_url || "未配置"}</Descriptions.Item>
            </Descriptions>

            <Form
              form={pushForm}
              layout="inline"
              initialValues={{ pushMode: cfg.push_mode, hookUrl: cfg.hook_url }}
              onFinish={(v) =>
                updatePush.mutate(v, {
                  onSuccess: () => notify.success("Webhook 配置已更新"),
                  onError: (e) => notify.error(e),
                })
              }
            >
              <Form.Item name="pushMode" label="推送模式" rules={[{ required: true }]}>
                <Select
                  style={{ width: 130 }}
                  options={[
                    { value: "webhook", label: "Webhook" },
                    { value: "ws", label: "WebSocket" },
                  ]}
                />
              </Form.Item>
              <Form.Item
                name="hookUrl"
                label="HTTPS 回调地址"
                style={{ minWidth: 360 }}
                rules={[
                  {
                    validator: async (_, v?: string) => {
                      const err = validateHttpsHookUrl(v, pushForm.getFieldValue("pushMode"));
                      if (err) throw new Error(err);
                    },
                  },
                ]}
              >
                <Input placeholder="https://your-service.example.com/hooks/hq" />
              </Form.Item>
              <Form.Item>
                <Button type="primary" htmlType="submit" loading={updatePush.isPending}>
                  保存推送配置
                </Button>
              </Form.Item>
            </Form>
          </Space>
        )}
      </Card>

      <Card
        title="账号默认飞书 / 钉钉群机器人绑定"
        extra={
          <Space size={6} wrap>
            <Tag color={plan?.feishuWebhook ? "green" : "default"}>
              飞书：{plan?.feishuWebhook ? "已绑定" : "未绑定"}
            </Tag>
            <Tag color={plan?.dingtalkWebhook ? "green" : "default"}>
              钉钉：{plan?.dingtalkWebhook ? "已绑定" : "未绑定"}
            </Tag>
            <Tag>默认通道：{plan?.channelDefault ?? "email"}</Tag>
          </Space>
        }
      >
        <Form
          form={imForm}
          layout="vertical"
          style={{ maxWidth: 640 }}
          onValuesChange={(changed: Record<string, unknown>) =>
            setImDirty((prev) => {
              const next = new Set(prev);
              for (const [k, value] of Object.entries(changed)) {
                const field = k as keyof ImBindingFormValues;
                if (isWebhookBindingFieldDirty(field, value as string | undefined, imOriginal)) next.add(field);
                else next.delete(field);
              }
              return next;
            })
          }
          onFinish={(v) => {
            const payload = buildWebhookBindingPayload(v, imDirty, imOriginal);
            updateIM.mutate(payload, {
              onSuccess: () => {
                setImDirty(new Set());
                notify.success("群机器人绑定已保存");
              },
              onError: (e) => notify.error(e),
            });
          }}
        >
          <Form.Item
            name="feishu"
            label="飞书机器人 Webhook（支持 URL|secret）"
            extra="回显为服务端脱敏值；未修改不会提交覆盖，清空后保存表示显式解绑"
          >
            <Input placeholder="https://open.feishu.cn/open-apis/bot/v2/hook/..." />
          </Form.Item>
          <Form.Item
            name="dingtalk"
            label="钉钉机器人 Webhook（支持 URL|secret|关键词）"
            extra="回显为服务端脱敏值；未修改不会提交覆盖，清空后保存表示显式解绑"
          >
            <Input placeholder="https://oapi.dingtalk.com/robot/send?access_token=..." />
          </Form.Item>
          <Form.Item name="channelDefault" label="默认告警通道">
            <Select allowClear placeholder="选择默认通道" options={buildChannelDefaultOptions(plan?.allowSms)} />
          </Form.Item>
          <Button type="primary" htmlType="submit" loading={updateIM.isPending}>
            保存机器人绑定
          </Button>
        </Form>
      </Card>

      <Modal
        title="请妥善保存 App Secret（仅展示一次）"
        open={issuedSecret !== null}
        onOk={() => setIssuedSecret(null)}
        onCancel={() => setIssuedSecret(null)}
        cancelButtonProps={{ style: { display: "none" } }}
      >
        {issuedSecret && (
          <Descriptions column={1} size="small" bordered>
            <Descriptions.Item label="Access Key">
              <Typography.Text copyable>{issuedSecret.ak}</Typography.Text>
            </Descriptions.Item>
            <Descriptions.Item label="App Secret">
              <Typography.Text copyable strong>
                {issuedSecret.sk}
              </Typography.Text>
            </Descriptions.Item>
          </Descriptions>
        )}
      </Modal>
    </Space>
  );
}

/** Hooks 与策略雷达工作台（docs/14 P2-4 / P3）。 */
export function HooksPage() {
  return (
    <Tabs
      defaultActiveKey="radars"
      items={[
        { key: "radars", label: "策略雷达（动态选股池）", children: <RadarsTab /> },
        { key: "multi-endpoints", label: "多端点 & 模板", children: <MultiEndpointsTab /> },
        { key: "open-platform", label: "开放平台 AK/SK", children: <OpenPlatformTab /> },
      ]}
    />
  );
}
