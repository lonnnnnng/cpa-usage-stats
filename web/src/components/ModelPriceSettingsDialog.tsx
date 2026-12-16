import { Search } from "lucide-react";
import { useEffect, useMemo, useState } from "react";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { formatters } from "@/lib/format";
import { t } from "@/lib/messages";
import { type PricingTable, priceFor } from "@/lib/pricing";

interface ModelPriceSettingsDialogProps {
  open: boolean;
  table: PricingTable | null;
  onClose: () => void;
  onSelect: (modelName: string) => void;
}

export function ModelPriceSettingsDialog({ open, table, onClose, onSelect }: ModelPriceSettingsDialogProps) {
  const [modelName, setModelName] = useState("");
  const modelIds = useMemo(() => Object.keys(table?.models ?? {}), [table]);
  const normalizedQuery = modelName.trim().toLowerCase();
  const matches = useMemo(() => {
    if (!normalizedQuery) return [];
    return modelIds.filter((model) => model.toLowerCase().includes(normalizedQuery)).slice(0, 8);
  }, [modelIds, normalizedQuery]);
  const currentMatch = normalizedQuery ? priceFor(table, { model: modelName.trim() }) : null;

  useEffect(() => {
    if (open) setModelName("");
  }, [open]);

  const chooseModel = (value = modelName) => {
    const selected = value.trim();
    if (selected) onSelect(selected);
  };

  return (
    <Dialog open={open} onOpenChange={(next) => !next && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{t("pricing.model_settings.title")}</DialogTitle>
          <DialogDescription>{t("pricing.model_settings.desc")}</DialogDescription>
        </DialogHeader>

        <div className="space-y-3">
          <div className="relative">
            <Search className="absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
            <Input
              autoFocus
              value={modelName}
              onChange={(event) => setModelName(event.target.value)}
              onKeyDown={(event) => {
                if (event.key === "Enter") {
                  event.preventDefault();
                  chooseModel();
                }
              }}
              placeholder={t("pricing.model_settings.search")}
              aria-label={t("pricing.model_settings.search")}
              className="pl-9 font-mono"
            />
          </div>

          {currentMatch ? (
            <p className="text-xs text-muted-foreground">
              {t(
                currentMatch.matchType === "custom"
                  ? "pricing.model_settings.custom_price"
                  : "pricing.model_settings.source_price",
                {
                  provider: currentMatch.providerId,
                  input: formatters.formatUnitPrice(currentMatch.price.input),
                  output: formatters.formatUnitPrice(currentMatch.price.output),
                },
              )}
            </p>
          ) : normalizedQuery ? (
            <p className="text-xs text-muted-foreground">{t("pricing.model_settings.no_source_price")}</p>
          ) : null}

          {matches.length > 0 && (
            <div className="max-h-56 divide-y overflow-y-auto rounded-md border">
              {matches.map((match) => (
                <button
                  key={match}
                  type="button"
                  className="flex w-full min-w-0 items-center justify-between gap-3 px-3 py-2 text-left text-xs hover:bg-muted/60"
                  onClick={() => setModelName(match)}
                >
                  <span className="min-w-0 truncate font-mono">{match}</span>
                  <span className="shrink-0 text-muted-foreground">{t("pricing.model_settings.select")}</span>
                </button>
              ))}
            </div>
          )}

          <div className="flex justify-end">
            <Button type="button" size="sm" disabled={!modelName.trim()} onClick={() => chooseModel()}>
              {t("pricing.model_settings.edit")}
            </Button>
          </div>
        </div>
      </DialogContent>
    </Dialog>
  );
}
