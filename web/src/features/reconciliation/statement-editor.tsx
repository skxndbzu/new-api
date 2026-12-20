import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";

import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogFooter,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { api } from "@/lib/api";
import { requireServerSuccess } from "@/lib/server-error-message";

const fields = [
  ["account", "Account", true],
  ["channels", "Channel IDs", true],
  ["unit", "Upstream unit", true],
  ["opening", "Opening balance", true],
  ["closing", "Closing balance", true],
  ["net_credit", "Net credits", true],
  ["unit_cost_cny", "Unit cost (CNY)", false],
  ["business_income_cny", "Revenue (CNY)", false],
  ["private_cost_cny", "Private cost (CNY)", false],
  ["test_cost_cny", "Test cost (CNY)", false],
  ["unassigned_cost_cny", "Unassigned cost (CNY)", false],
  ["evidence", "Statement reference", true],
] as const;

export type Statement = Record<(typeof fields)[number][0], string> & {
  revision: number;
};

export function StatementEditor({
  day,
  channelID,
  statement,
  onClose,
}: {
  channelID?: number;
  day: string;
  statement?: Statement;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const client = useQueryClient();
  const save = useMutation({
    mutationFn: async (form: FormData) => {
      const data = Object.fromEntries(
        fields.map(([name]) => [name, String(form.get(name) ?? "").trim()]),
      );
      const res = await api.post("/api/reconciliation/statements", {
        ...data,
        day,
        revision: statement?.revision ?? 0,
      });
      requireServerSuccess(res.data);
    },
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: ["reconciliation", day] });
      onClose();
    },
  });
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !save.isPending) onClose();
      }}
    >
      <DialogContent className="max-h-[90vh] overflow-y-auto sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>
            {t("Account statements")} · {day}
          </DialogTitle>
        </DialogHeader>
        <form
          onSubmit={(event) => {
            event.preventDefault();
            save.mutate(new FormData(event.currentTarget));
          }}
        >
          <div className="grid gap-4 sm:grid-cols-2">
            {fields.map(([name, label, required]) => (
              <div className="grid gap-2" key={name}>
                <Label htmlFor={`statement-${name}`}>{t(label)}</Label>
                <Input
                  id={`statement-${name}`}
                  name={name}
                  defaultValue={
                    statement?.[name] ?? (name === "channels" ? channelID : "")
                  }
                  required={required}
                  readOnly={name === "account" && !!statement}
                />
              </div>
            ))}
          </div>
          {save.isError && <p role="alert">{save.error.message}</p>}
          <DialogFooter className="mt-5">
            <Button
              variant="outline"
              type="button"
              disabled={save.isPending}
              onClick={onClose}
            >
              {t("Cancel")}
            </Button>
            <Button type="submit" disabled={save.isPending}>
              {t("Save")}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
