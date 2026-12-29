import { useInvalidatingMutation } from "@hq/web-core";
import { useMutation, useQuery } from "@tanstack/react-query";
import { call } from "@/shared/api/client";

export interface ChannelRow {
  id: string;
  channel: "mail" | "sms";
  name: string;
  enabled: boolean;
  /** 敏感字段由 notify 服务端脱敏（secretx.MaskSecret） */
  config: Record<string, unknown>;
}

export interface MailConfigReq {
  name: string;
  host: string;
  port: number;
  tls_mode?: string;
  username: string;
  password: string;
  sender: string;
  enabled: boolean;
}

export interface SmsConfigReq {
  name: string;
  provider?: string;
  endpoint?: string;
  ak_id: string;
  ak_secret: string;
  sign: string;
  template: string;
  enabled: boolean;
}

const KEY = ["admin", "channels"] as const;

export const useChannels = () =>
  useQuery({
    queryKey: KEY,
    queryFn: ({ signal }) => call<{ items: ChannelRow[] }>("/notify", "/internal/v1/channels", { signal }),
    select: (d) => d.items,
  });

export const usePutMail = () =>
  useInvalidatingMutation(
    (cfg: MailConfigReq) => call<{ id: string }>("/notify", "/internal/v1/channels/mail", { method: "PUT", json: cfg }),
    [KEY],
  );

export const usePutSms = () =>
  useInvalidatingMutation(
    (cfg: SmsConfigReq) => call<{ id: string }>("/notify", "/internal/v1/channels/sms", { method: "PUT", json: cfg }),
    [KEY],
  );

/** SMTP 握手可能较慢，超时放宽到 20s */
export const useTestMail = () =>
  useMutation({
    mutationFn: (to: string) =>
      call<{ sent: boolean }>("/notify", "/internal/v1/channels/mail/test", {
        method: "POST",
        json: { to },
        timeout: 20_000,
      }),
  });
