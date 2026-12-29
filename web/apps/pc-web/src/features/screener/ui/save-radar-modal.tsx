import { type AIFrequencyPreviewResp, CHANNEL_OPTIONS, INTERVAL_OPTIONS, type WebhookEndpoint } from "@hq/shared";
import { Alert, Form, type FormInstance, Input, Modal, Select, Space, Statistic, Switch, Typography } from "antd";
import type { FrequencyAssessment } from "../lib/frequency";
import { tradingHoursHint } from "../lib/radar";
import type { RadarDraftForm } from "../model/use-screener-workbench";

export interface SaveRadarModalProps {
  open: boolean;
  market: string;
  form: FormInstance<RadarDraftForm>;
  confirmLoading: boolean;
  enabledEndpoints: readonly WebhookEndpoint[];
  frequencyLoading: boolean;
  frequencyError: boolean;
  frequencyData: AIFrequencyPreviewResp | undefined;
  freqAssessment: FrequencyAssessment | null;
  onCancel: () => void;
  onFinish: (values: RadarDraftForm) => void;
}

/** 保存为策略雷达弹窗：内嵌近 30 天命中频次评估，支持全通道（含企业微信）与多端点绑定。 */
export function SaveRadarModal({
  open,
  market,
  form,
  confirmLoading,
  enabledEndpoints,
  frequencyLoading,
  frequencyError,
  frequencyData,
  freqAssessment,
  onCancel,
  onFinish,
}: SaveRadarModalProps) {
  return (
    <Modal
      title="保存为策略雷达（动态选股池 Hook）"
      open={open}
      onCancel={onCancel}
      onOk={() => form.submit()}
      confirmLoading={confirmLoading}
    >
      {open && (
        <div style={{ marginBottom: 12 }}>
          {frequencyLoading ? (
            <Alert type="info" showIcon title="正在统计近 30 天命中频次…" />
          ) : frequencyError ? (
            <Alert type="warning" showIcon title="命中频次预览暂不可用（不影响保存雷达）" />
          ) : frequencyData && freqAssessment ? (
            <Space orientation="vertical" size={6} style={{ width: "100%" }}>
              <Alert
                type={freqAssessment.level === "warning" ? "warning" : "info"}
                showIcon
                title={freqAssessment.title}
                description={freqAssessment.detail}
              />
              <Space size={20} wrap>
                <Statistic title="日均命中" value={frequencyData.avg_daily} precision={1} suffix="只" />
                <Statistic title="峰值" value={frequencyData.max_daily} suffix="只" />
                <Statistic title="最低" value={frequencyData.min_daily} suffix="只" />
              </Space>
              {frequencyData.recent.length > 0 && (
                <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                  最近 {frequencyData.recent.length} 天：
                  {frequencyData.recent
                    .slice(-7)
                    .map((p) => `${p.date} ${p.hits}只`)
                    .join(" / ")}
                </Typography.Text>
              )}
            </Space>
          ) : null}
        </div>
      )}
      <Form<RadarDraftForm> form={form} layout="vertical" onFinish={onFinish}>
        <Form.Item name="name" label="雷达名称" rules={[{ required: true, message: "请输入雷达名称" }]}>
          <Input maxLength={64} placeholder="如：主板均线多头放量雷达" />
        </Form.Item>
        <Form.Item name="intervalSec" label="全市场扫描间隔" rules={[{ required: true }]}>
          <Select options={[...INTERVAL_OPTIONS]} />
        </Form.Item>
        <Form.Item name="channelPrefer" label="默认兜底通道" rules={[{ required: true }]}>
          <Select options={[...CHANNEL_OPTIONS]} />
        </Form.Item>
        {enabledEndpoints.length > 0 && (
          <Form.Item name="endpointIds" label="绑定自定义多端点（可选，优先于默认通道）">
            <Select
              mode="multiple"
              allowClear
              placeholder="选择一个或多个自定义 Hook 端点"
              options={enabledEndpoints.map((ep) => ({
                value: ep.id,
                label: `${ep.name} (${ep.endpointType})`,
              }))}
            />
          </Form.Item>
        )}
        <Form.Item name="tradingHoursOnly" label={tradingHoursHint(market)} valuePropName="checked">
          <Switch />
        </Form.Item>
      </Form>
    </Modal>
  );
}
