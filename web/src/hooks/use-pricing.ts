import { useCallback, useEffect, useState } from "react";
import {
  invalidateCustomPricing,
  loadPricing,
  loadPricingMultipliers,
  type PricingMultiplierSettings,
  type PricingTable,
  refreshPricingMultipliers,
  savePricingMultipliers,
} from "@/lib/pricing";

export interface PricingState {
  table: PricingTable | null;
  multipliers: PricingMultiplierSettings;
  loading: boolean;
  error: string;
  /** 强制重新拉取 models.dev 目录 */
  refresh: () => void;
  /** 自定义价格改动后重新匹配（无需重新拉取目录） */
  reload: () => void;
  saveMultipliers: (settings: PricingMultiplierSettings) => void;
}

/** 加载 models.dev 价格表（带本地缓存）并暴露手动刷新。 */
export function usePricing(): PricingState {
  const [table, setTable] = useState<PricingTable | null>(null);
  const [multipliers, setMultipliers] = useState<PricingMultiplierSettings>(() => loadPricingMultipliers());
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [, setCustomVersion] = useState(0);
  const [request, setRequest] = useState({ id: 0, force: false });

  useEffect(() => {
    let alive = true;
    setLoading(true);
    loadPricing(request.force)
      .then((next) => {
        if (!alive) return;
        setTable(next);
        setError("");
      })
      .catch((err: unknown) => {
        if (!alive) return;
        setError(err instanceof Error ? err.message : String(err));
      })
      .finally(() => {
        if (alive) setLoading(false);
      });
    return () => {
      alive = false;
    };
  }, [request]);

  const refresh = useCallback(() => setRequest((prev) => ({ id: prev.id + 1, force: true })), []);
  const reload = useCallback(() => {
    invalidateCustomPricing();
    // 作者：long。改价只触发重新计价，不取消正在进行的官方目录强制刷新。
    setCustomVersion((value) => value + 1);
  }, []);
  const updateMultipliers = useCallback((next: PricingMultiplierSettings) => {
    savePricingMultipliers(next);
    setMultipliers(loadPricingMultipliers());
  }, []);
  useEffect(() => {
    // 作者：long。其他标签页改价或调整倍率后也刷新当前费用，避免继续显示旧计价。
    const changed = (event: StorageEvent) => {
      if (event.key === null || event.key === "cpa-usage-stats.custom-pricing.v1") reload();
      if (event.key === null || event.key === "cpa-usage-stats.pricing-multipliers.v1") {
        refreshPricingMultipliers();
        setMultipliers(loadPricingMultipliers());
      }
    };
    window.addEventListener("storage", changed);
    return () => window.removeEventListener("storage", changed);
  }, [reload]);

  return { table, multipliers, loading, error, refresh, reload, saveMultipliers: updateMultipliers };
}
