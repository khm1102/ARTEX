"use client";

import { useEffect, useState } from "react";

import { CheckIcon, ChevronsUpDownIcon, Loader2Icon } from "lucide-react";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Command, CommandEmpty, CommandGroup, CommandInput, CommandItem, CommandList } from "@/components/ui/command";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { ClaudeCLIModel } from "@/lib/types";

// Effort value meaning "not sent" in the profile form (see NONE in page.tsx).
const EFFORT_NONE = "none";

type Props = {
  model: string;
  /** Form effort: a level, or "none" when the CLI default should apply. */
  effort: string;
  onModelChange: (id: string) => void;
  onEffortChange: (effort: string) => void;
};

/**
 * Click-to-select model list in the style of Claude Code's `/model` command:
 * one row per model (label, description, id), a check on the current one, and
 * an effort selector beneath it. The catalog comes from the server because the
 * CLI cannot list models itself.
 */
export function ClaudeModelPicker({ model, effort, onModelChange, onEffortChange }: Props) {
  const [open, setOpen] = useState(false);
  const [models, setModels] = useState<ClaudeCLIModel[]>([]);
  const [efforts, setEfforts] = useState<string[]>([]);
  const [loading, setLoading] = useState(true);
  const [failed, setFailed] = useState(false);
  const [query, setQuery] = useState("");

  useEffect(() => {
    let cancelled = false;
    api
      .claudeCLIModels()
      .then((r) => {
        if (cancelled) return;
        setModels(r.models);
        setEfforts(r.efforts);
      })
      .catch(() => {
        if (!cancelled) setFailed(true);
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, []);

  const current = models.find((m) => m.id === model || m.alias === model);
  const q = query.trim();
  const customId = q !== "" && !models.some((m) => m.id === q || m.alias === q) ? q : "";
  // Only the levels the selected model supports are offered; an unknown (custom)
  // model keeps the full documented list.
  const allowed = current?.efforts ?? efforts;

  return (
    <div className="grid gap-3">
      <Popover
        open={open}
        onOpenChange={(o) => {
          setOpen(o);
          if (!o) setQuery("");
        }}
        modal
      >
        <PopoverTrigger asChild>
          <Button
            id="p-model"
            type="button"
            variant="outline"
            role="combobox"
            aria-expanded={open}
            className="h-auto justify-between py-2 text-start"
          >
            <span className="grid min-w-0 gap-0.5">
              <span className="truncate font-medium text-sm">
                {loading ? t("Loading models…") : (current?.label ?? (model || t("Select a model")))}
              </span>
              {model && <span className="truncate font-mono text-muted-foreground text-xs">{model}</span>}
            </span>
            {loading ? <Loader2Icon className="animate-spin" /> : <ChevronsUpDownIcon className="opacity-50" />}
          </Button>
        </PopoverTrigger>
        <PopoverContent className="w-(--radix-popover-trigger-width) min-w-80 p-0" align="start">
          <Command>
            <CommandInput placeholder={t("Search or type a model id…")} value={query} onValueChange={setQuery} />
            <CommandList>
              <CommandEmpty>{failed ? t("Could not load the model list") : t("No matching model")}</CommandEmpty>
              <CommandGroup>
                {models.map((m) => (
                  <CommandItem
                    key={m.id}
                    value={`${m.label} ${m.id} ${m.alias}`}
                    data-checked={m.id === model || m.alias === model}
                    onSelect={() => {
                      onModelChange(m.id);
                      // Drop an effort the new model does not support.
                      if (effort !== EFFORT_NONE && !m.efforts.includes(effort)) onEffortChange(EFFORT_NONE);
                      setOpen(false);
                    }}
                  >
                    <div className="grid min-w-0 gap-0.5">
                      <span className="flex items-center gap-2 text-sm">
                        {m.label}
                        {m.recommended && (
                          <Badge variant="secondary" className="px-1.5 py-0 text-[10px]">
                            {t("Recommended")}
                          </Badge>
                        )}
                      </span>
                      <span className="truncate text-muted-foreground text-xs">{m.description}</span>
                      <span className="truncate font-mono text-[11px] text-muted-foreground">{m.id}</span>
                    </div>
                  </CommandItem>
                ))}
                {customId && (
                  <CommandItem
                    value={`custom ${customId}`}
                    onSelect={() => {
                      onModelChange(customId);
                      setOpen(false);
                    }}
                  >
                    <CheckIcon className="opacity-0" />
                    <span className="text-sm">{t("Use custom id “{id}”", { id: customId })}</span>
                  </CommandItem>
                )}
              </CommandGroup>
            </CommandList>
          </Command>
        </PopoverContent>
      </Popover>

      <div className="grid gap-1.5">
        <span className="text-muted-foreground text-xs">{t("Effort")}</span>
        <ToggleGroup
          type="single"
          variant="outline"
          size="sm"
          spacing={0}
          value={effort}
          // Re-clicking the active level deselects it; Radix reports "" then.
          onValueChange={(v) => onEffortChange(v === "" ? EFFORT_NONE : v)}
          aria-label={t("Effort")}
        >
          <ToggleGroupItem value={EFFORT_NONE}>{t("Default")}</ToggleGroupItem>
          {efforts.map((level) => (
            <ToggleGroupItem key={level} value={level} disabled={!allowed.includes(level)}>
              {level}
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
      </div>
    </div>
  );
}
