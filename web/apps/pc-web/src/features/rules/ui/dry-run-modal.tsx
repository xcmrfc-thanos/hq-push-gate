import type { AlertRule, DryRunRuleResp } from "@hq/shared";
import { Button, Descriptions, Modal, Space, Tag } from "antd";
import { describeRuleCondition } from "../lib/rule-condition";

export interface DryRunModalProps {
  target: AlertRule | null;
  result: DryRunRuleResp | null;
  onClose: () => void;
}

/** 规则即时试跑（Dry-Run）结果弹窗：展示当前实时快照与命中评估详情。 */
export function DryRunModal({ target, result, onClose }: DryRunModalProps) {
  return (
    <Modal
      title={`规则试跑 · ${target?.symbol ?? ""}`}
      open={target !== null}
      onCancel={onClose}
      footer={<Button onClick={onClose}>关闭</Button>}
    >
      {target && (
        <Space orientation="vertical" style={{ width: "100%" }}>
          <Descriptions size="small" column={1} bordered>
            <Descriptions.Item label="规则条件">{describeRuleCondition(target)}</Descriptions.Item>
            <Descriptions.Item label="是否立即命中">
              {result ? (
                <Tag color={result.matched ? "green" : "default"}>{result.matched ? "立即命中" : "未命中"}</Tag>
              ) : (
                "试跑中..."
              )}
            </Descriptions.Item>
          </Descriptions>
          {result && (
            <Descriptions size="small" column={2} bordered title="当前实时快照 vs 阈值">
              <Descriptions.Item label="当前价">{result.currentPrice}</Descriptions.Item>
              <Descriptions.Item label="当前涨跌幅">{result.currentPct}%</Descriptions.Item>
              <Descriptions.Item label="当前成交量">{result.currentVolume}</Descriptions.Item>
              <Descriptions.Item label="当前成交额">{result.currentAmount}</Descriptions.Item>
              <Descriptions.Item label="评估原因" span={2}>
                {result.reason || "-"}
              </Descriptions.Item>
            </Descriptions>
          )}
        </Space>
      )}
    </Modal>
  );
}
