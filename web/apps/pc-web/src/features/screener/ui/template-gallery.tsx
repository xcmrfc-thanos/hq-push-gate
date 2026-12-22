import { type CondNode, SCREENER_TEMPLATES, type ScreenerTemplate, type ScreenFilters } from "@hq/shared";
import { Button, Card, Empty, Input, Space, Tag, Typography } from "antd";
import { useState } from "react";
import { addFavorite, loadFavorites, persistFavorites, removeFavorite, type ScreenerFavorite } from "../lib/favorites";

export interface ScreenerTemplatePayload {
  condition: CondNode;
  filters?: ScreenFilters;
  sortBy: string;
  name?: string;
}

export interface TemplateGalleryProps {
  /** 当前工作台状态：有 cond 时才允许收藏为「我的方案」 */
  current?: {
    condition: CondNode;
    filters: ScreenFilters;
    sortBy: string;
  } | null;
  onApply: (payload: ScreenerTemplatePayload) => void;
}

function applyTemplate(template: ScreenerTemplate): ScreenerTemplatePayload {
  return {
    condition: template.condition,
    filters: template.filters,
    sortBy: template.sortBy,
    name: template.name,
  };
}

function applyFavorite(favorite: ScreenerFavorite): ScreenerTemplatePayload {
  return {
    condition: favorite.condition,
    filters: favorite.filters,
    sortBy: favorite.sortBy,
    name: favorite.name,
  };
}

/**
 * 8 套精选模板库（@hq/shared SCREENER_TEMPLATES）+ 我的收藏方案（localStorage 持久化，一键复跑）。
 */
export function TemplateGallery({ current, onApply }: TemplateGalleryProps) {
  const [favorites, setFavorites] = useState<ScreenerFavorite[]>(() => loadFavorites());
  const [favName, setFavName] = useState("");
  const [expanded, setExpanded] = useState(true);

  const saveCurrent = () => {
    if (!current) return;
    const next = addFavorite(favorites, {
      name: favName,
      condition: current.condition,
      filters: current.filters,
      sortBy: current.sortBy,
    });
    setFavorites(next);
    persistFavorites(next);
    setFavName("");
  };

  const deleteFavorite = (id: string) => {
    const next = removeFavorite(favorites, id);
    setFavorites(next);
    persistFavorites(next);
  };

  const applyFavoriteItem = (item: ScreenerFavorite) => {
    onApply(applyFavorite(item));
  };

  return (
    <Card
      size="small"
      style={{ marginTop: 10 }}
      title={
        <Space size={6}>
          <Typography.Text strong>精选模板库</Typography.Text>
          <Typography.Text type="secondary" style={{ fontSize: 12, fontWeight: 400 }}>
            {SCREENER_TEMPLATES.length} 套一键套用 · 收藏方案保存在本机
          </Typography.Text>
        </Space>
      }
      extra={
        <Button
          size="small"
          type="text"
          aria-expanded={expanded}
          aria-label={expanded ? "收起模板库" : "展开模板库"}
          onClick={() => setExpanded((v) => !v)}
        >
          {expanded ? "收起" : "展开"}
        </Button>
      }
    >
      {expanded && (
        <Space orientation="vertical" size={10} style={{ width: "100%" }}>
          <Space wrap size={8}>
            {SCREENER_TEMPLATES.map((template) => (
              <Space
                key={template.id}
                size={4}
                style={{
                  border: "1px solid #f0f0f0",
                  borderRadius: 6,
                  padding: "4px 8px",
                  maxWidth: 360,
                }}
              >
                <Tag color="blue" style={{ marginInlineEnd: 0 }}>
                  {template.category}
                </Tag>
                <Typography.Text strong style={{ fontSize: 13 }}>
                  {template.name}
                </Typography.Text>
                <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                  {template.description}
                </Typography.Text>
                <Button
                  size="small"
                  type="link"
                  aria-label={`套用模板 ${template.name}`}
                  onClick={() => onApply(applyTemplate(template))}
                >
                  套用
                </Button>
              </Space>
            ))}
          </Space>

          <Space wrap size={8} align="center">
            <Typography.Text strong style={{ fontSize: 13 }}>
              我的收藏方案
            </Typography.Text>
            <Input
              size="small"
              aria-label="收藏方案名称"
              placeholder="方案名称（可选）"
              value={favName}
              maxLength={32}
              style={{ width: 180 }}
              onChange={(e) => setFavName(e.target.value)}
              onPressEnter={saveCurrent}
            />
            <Button size="small" aria-label="收藏当前方案" disabled={!current} onClick={saveCurrent}>
              收藏当前方案
            </Button>
          </Space>

          {favorites.length === 0 ? (
            <Empty
              image={Empty.PRESENTED_IMAGE_SIMPLE}
              description="暂无收藏方案：调好条件与过滤后点击「收藏当前方案」"
              style={{ margin: "4px 0" }}
            />
          ) : (
            <Space wrap size={8}>
              {favorites.map((fav) => (
                <Space
                  key={fav.id}
                  size={4}
                  style={{ border: "1px solid #f0f0f0", borderRadius: 6, padding: "4px 8px" }}
                >
                  <Tag color="gold" style={{ marginInlineEnd: 0 }}>
                    收藏
                  </Tag>
                  <Typography.Text style={{ fontSize: 13 }}>{fav.name}</Typography.Text>
                  <Button
                    size="small"
                    type="link"
                    aria-label={`复跑收藏 ${fav.name}`}
                    onClick={() => applyFavoriteItem(fav)}
                  >
                    一键复跑
                  </Button>
                  <Button
                    size="small"
                    type="text"
                    danger
                    aria-label={`删除收藏 ${fav.name}`}
                    onClick={() => deleteFavorite(fav.id)}
                  >
                    删除
                  </Button>
                </Space>
              ))}
            </Space>
          )}
        </Space>
      )}
    </Card>
  );
}
