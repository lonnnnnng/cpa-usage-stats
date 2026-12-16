import { Plus, Trash2 } from "lucide-react";
import { useEffect, useState } from "react";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { t } from "@/lib/messages";
import type { PricingMultiplierSettings } from "@/lib/pricing";

interface PricingMultiplierDialogProps {
  open: boolean;
  settings: PricingMultiplierSettings;
  providers: string[];
  onClose: () => void;
  onSave: (settings: PricingMultiplierSettings) => void;
}

interface ProviderDraft {
  id: string;
  provider: string;
  multiplier: string;
}

function multiplierInputValue(value: number): string {
  return Number.isInteger(value) ? value.toFixed(1) : String(value);
}

export function PricingMultiplierDialog({ open, settings, providers, onClose, onSave }: PricingMultiplierDialogProps) {
  const [defaultMultiplier, setDefaultMultiplier] = useState("1.0");
  const [providerDrafts, setProviderDrafts] = useState<ProviderDraft[]>([]);

  useEffect(() => {
    if (!open) return;
    setDefaultMultiplier(multiplierInputValue(settings.defaultMultiplier));
    setProviderDrafts(
      Object.entries(settings.providers).map(([provider, multiplier]) => ({
        id: provider,
        provider,
        multiplier: multiplierInputValue(multiplier),
      })),
    );
  }, [open, settings]);

  const defaultValue = Number(defaultMultiplier);
  const normalizedProviders = providerDrafts.map((item) => item.provider.trim().toLocaleLowerCase());
  const valuesAreValid =
    defaultMultiplier.trim() !== "" &&
    Number.isFinite(defaultValue) &&
    defaultValue >= 0 &&
    providerDrafts.every((item) => {
      const multiplier = Number(item.multiplier);
      return (
        item.provider.trim() !== "" && item.multiplier.trim() !== "" && Number.isFinite(multiplier) && multiplier >= 0
      );
    }) &&
    new Set(normalizedProviders).size === normalizedProviders.length;

  const updateProvider = (index: number, patch: Partial<ProviderDraft>) => {
    setProviderDrafts((current) =>
      current.map((item, itemIndex) => (itemIndex === index ? { ...item, ...patch } : item)),
    );
  };

  const save = () => {
    if (!valuesAreValid) return;
    const providerSettings = Object.fromEntries(
      providerDrafts.map((item) => [item.provider.trim().toLocaleLowerCase(), Number(item.multiplier)]),
    );
    onSave({ defaultMultiplier: defaultValue, providers: providerSettings });
    onClose();
  };

  return (
    <Dialog open={open} onOpenChange={(next) => !next && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{t("pricing.multiplier.title")}</DialogTitle>
          <DialogDescription>{t("pricing.multiplier.desc")}</DialogDescription>
        </DialogHeader>

        <div className="space-y-5">
          <div className="grid grid-cols-[1fr_8rem] items-center gap-3">
            <Label htmlFor="default-pricing-multiplier">{t("pricing.multiplier.default")}</Label>
            <Input
              id="default-pricing-multiplier"
              type="number"
              min="0"
              step="0.1"
              value={defaultMultiplier}
              onChange={(event) => setDefaultMultiplier(event.target.value)}
              className="font-mono tabular-nums"
            />
          </div>

          <div className="space-y-3">
            <div className="flex items-center justify-between">
              <Label>{t("pricing.multiplier.providers")}</Label>
              <Button
                type="button"
                variant="outline"
                size="xs"
                className="gap-1"
                onClick={() =>
                  setProviderDrafts((current) => [
                    ...current,
                    { id: crypto.randomUUID(), provider: "", multiplier: "1.0" },
                  ])
                }
              >
                <Plus />
                {t("pricing.multiplier.add")}
              </Button>
            </div>

            <datalist id="pricing-provider-options">
              {providers.map((provider) => (
                <option key={provider} value={provider} />
              ))}
            </datalist>

            {providerDrafts.length === 0 ? (
              <p className="text-xs text-muted-foreground">{t("pricing.multiplier.empty")}</p>
            ) : (
              <div className="max-h-64 space-y-2 overflow-y-auto pr-1">
                {providerDrafts.map((item, index) => (
                  <div key={item.id} className="grid grid-cols-[minmax(0,1fr)_8rem_auto] gap-2">
                    <Input
                      list="pricing-provider-options"
                      value={item.provider}
                      aria-label={t("pricing.multiplier.provider_name")}
                      placeholder={t("pricing.multiplier.provider_placeholder")}
                      onChange={(event) => updateProvider(index, { provider: event.target.value })}
                    />
                    <Input
                      type="number"
                      min="0"
                      step="0.1"
                      value={item.multiplier}
                      aria-label={t("pricing.multiplier.provider_value", { provider: item.provider || "—" })}
                      onChange={(event) => updateProvider(index, { multiplier: event.target.value })}
                      className="font-mono tabular-nums"
                    />
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-sm"
                      aria-label={t("pricing.multiplier.remove", { provider: item.provider || "—" })}
                      onClick={() =>
                        setProviderDrafts((current) => current.filter((_, itemIndex) => itemIndex !== index))
                      }
                    >
                      <Trash2 />
                    </Button>
                  </div>
                ))}
              </div>
            )}
          </div>
        </div>

        <DialogFooter>
          <Button type="button" variant="outline" size="sm" onClick={onClose}>
            {t("common.cancel")}
          </Button>
          <Button type="button" size="sm" onClick={save} disabled={!valuesAreValid}>
            {t("pricing.multiplier.save")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
