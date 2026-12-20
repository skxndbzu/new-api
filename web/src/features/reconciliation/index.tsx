import { useMutation, useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";

import { ConfirmDialog } from "@/components/confirm-dialog";
import { StaticDataTable } from "@/components/data-table";
import { SectionPageLayout } from "@/components/layout";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  NativeSelect,
  NativeSelectOption,
} from "@/components/ui/native-select";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Textarea } from "@/components/ui/textarea";
import { updateChannelBalance } from "@/features/channels/api";
import { downloadCsv } from "@/features/usage-logs/lib/export";
import { toIntlLocale } from "@/i18n/languages";
import { api } from "@/lib/api";
import { formatReconciliationUSD } from "@/lib/currency";
import { formatNumber } from "@/lib/format";
import { requireServerSuccess } from "@/lib/server-error-message";

import { RecipientSettings } from "./recipient-settings";
import { SourceSettings } from "./source-settings";
import { StatementEditor, type Statement } from "./statement-editor";
import { WalletHistory } from "./wallet-history";

type Bucket = {
  status: string;
  count: number;
  excess: number;
  shortfall: number;
};
type Channel = {
  channel: number;
  requests: number;
  charge_quota: number;
  test_requests: number;
  test_quota: number;
  errors: number;
};
type Account = Statement & {
  id: number;
  account: string;
  usage: string;
  unit: string;
  cost_cny: string;
  business_cost_cny: string;
  business_income_cny: string;
  profit_cny: string;
  evidence: string;
};
type Reading = { amount: string; unit: string; observed_at: number };
type Evidence = {
  last_reading?: Reading;
  channel_id: number;
  last_status?: string;
  account: string;
  mode: string;
  opening: Reading | null;
  closing: Reading | null;
  usage: string | null;
  status: string;
};
type Day = {
  wallet: Bucket[];
  channels: Channel[];
  channel_names: Record<string, string>;
  quota_per_usd: number;
  accounts: Account[];
  upstream_evidence: Evidence[];
  wallet_coverage?: { first_recorded_at: number; last_checked_at: number };
  totals?: {
    covered_accounts: number;
    income_cny?: string;
    business_cost_cny?: string;
    profit_cny?: string;
  };
};
type ChannelBalances = {
  channels: {
    id: number;
    name: string;
    balance: number;
    balance_updated_time: number;
    unit: string;
  }[];
  wallet_snapshots: (Reading & { channel_id: number; status: string })[];
};

type Alert = {
  review_status: string;
  review_note: string;
  reviewed_by: number;
  reviewed_at: number;
  id: number;
  user_id: number;
  movement_id: number;
  reason: string;
  difference: number;
  delivery: string;
  recipient: string;
  created_at: number;
  attempts: number;
  delivered_at: number;
  next_attempt: number;
};

async function getReport<T>(path: string, params: Record<string, string>) {
  const response = await api.get<{ success: boolean; data: T }>(path, {
    params,
  });
  return requireServerSuccess(response.data).data;
}

export function ReconciliationPage() {
  const { t, i18n } = useTranslation();
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language);
  const number = (value: number) => formatNumber(value, locale);
  const dateTime = (value: number) =>
    value
      ? new Date(value * 1000).toLocaleString(locale, {
          timeZone: "Asia/Shanghai",
        })
      : "—";
  const [day, setDay] = useState(() =>
    new Date(Date.now() - 16 * 3600_000).toISOString().slice(0, 10),
  );
  const [tab, setTab] = useState("overview");
  const balances = useQuery({
    queryKey: ["reconciliation", "channel-balances"],
    queryFn: () =>
      getReport<ChannelBalances>("/api/reconciliation/channel-balances", {}),
    enabled: tab === "accounts",
  });
  const refreshBalance = useMutation({
    mutationFn: async (id: number) => {
      const result = requireServerSuccess(await updateChannelBalance(id));
      if (result.balance === undefined) throw new Error(t("Unavailable"));
    },
    onSuccess: async () => {
      await balances.refetch();
    },
  });
  const [walletUser, setWalletUser] = useState("");
  const [historyAccount, setHistoryAccount] = useState("");
  const [alertID, setAlertID] = useState<number>();
  const [alertFilter, setAlertFilter] = useState("open");
  const [reviewing, setReviewing] = useState<Alert | null>(null);
  const [note, setNote] = useState("");
  const [outcome, setOutcome] = useState("resolved");
  const [editing, setEditing] = useState<Account | number | "new" | null>(null);
  const csv = useMutation({
    mutationFn: async (selectedDay: string) => {
      const response = await api.get<string>("/api/reconciliation/daily", {
        params: { day: selectedDay, format: "csv" },
        responseType: "text",
      });
      if (!String(response.headers["content-type"]).startsWith("text/csv")) {
        throw new Error(t("Export failed"));
      }
      downloadCsv(`reconciliation-${selectedDay}.csv`, [response.data]);
    },
  });
  const report = useQuery({
    queryKey: ["reconciliation", day],
    queryFn: () => getReport<Day>("/api/reconciliation/daily", { day }),
  });
  const alerts = useQuery({
    queryKey: ["reconciliation", "alerts", alertFilter],
    queryFn: () =>
      getReport<{ rows: Alert[] }>("/api/reconciliation/alerts", {
        status: alertFilter,
      }),
    enabled: tab === "alerts",
  });
  const empty = t("No data");
  const review = useMutation({
    mutationFn: async (id: number) => {
      const response = await api.post(
        `/api/reconciliation/alerts/${id}/review`,
        { status: outcome, note: note.trim() },
      );
      requireServerSuccess(response.data);
    },
    onSuccess: async () => {
      setReviewing(null);
      await alerts.refetch();
    },
  });
  const history = useQuery({
    queryKey: ["reconciliation", day, "statements", historyAccount],
    queryFn: () =>
      getReport<{
        rows: (Statement & {
          id: number;
          operator_id: number;
          created_at: number;
        })[];
      }>("/api/reconciliation/statements", { day, account: historyAccount }),
    enabled: tab === "accounts" && historyAccount !== "",
  });
  const cell = (value: string) => value || "—";
  const data = report.data;
  const quotaPerUSD = data?.quota_per_usd ?? 0;
  const quotaUSD = (value: number) =>
    quotaPerUSD > 0
      ? formatReconciliationUSD(value / quotaPerUSD, locale)
      : "—";
  const snapshots = new Map(
    balances.data?.wallet_snapshots?.map((row) => [row.channel_id, row]),
  );
  const wallet = data?.wallet ?? [];
  const accounts = data?.accounts ?? [];
  const evidence = data?.upstream_evidence ?? [];
  const statementsByChannel = new Map<number, Account[]>();
  for (const account of accounts) {
    for (const id of account.channels.split(",").map(Number)) {
      const entries = statementsByChannel.get(id) ?? [];
      entries.push(account);
      statementsByChannel.set(id, entries);
    }
  }
  const withStatement =
    data?.channels.filter((row) => statementsByChannel.has(row.channel))
      .length ?? 0;
  const missing = evidence.filter(
    (row) => !accounts.some((account) => account.account === row.account),
  );
  const pending = wallet
    .filter((row) => !row.status)
    .reduce((sum, row) => sum + row.count, 0);
  const movements = wallet
    .filter((row) => row.status !== "batch_excess_refund")
    .reduce((sum, row) => sum + row.count, 0);
  const excess = wallet.reduce((sum, row) => sum + row.excess, 0);
  const shortfall = wallet.reduce((sum, row) => sum + row.shortfall, 0);
  const first = data?.wallet_coverage?.first_recorded_at ?? 0;
  const start = Date.parse(`${day}T00:00:00+08:00`) / 1000;
  const partial = first > start;
  const selectedStatement = accounts.find(
    (row) => row.account === historyAccount,
  );
  const selectedAlert =
    alerts.data?.rows?.find((row) => row.id === alertID) ??
    alerts.data?.rows?.[0];
  const reviewStatus = (status: string) => {
    switch (status) {
      case "resolved":
        return t("Completed");
      case "dismissed":
        return t("Ignore");
      case "info":
        return t("Daily summary");
      default:
        return t("Pending");
    }
  };
  const deliveryStatus = (status: string) => {
    switch (status) {
      case "sent":
        return t("SMTP accepted");
      case "retry":
        return t("Retry");
      case "sending":
        return t("Sending");
      case "unknown":
        return t("Unknown");
      default:
        return t("Pending");
    }
  };
  const accountTable = (
    <StaticDataTable
      data={accounts}
      emptyContent={empty}
      getRowKey={(row) => row.id}
      columns={[
        {
          id: "account",
          header: t("Account"),
          cell: (row) => (
            <Button
              variant="link"
              onClick={() => {
                setHistoryAccount(row.account);
                setTab("accounts");
              }}
            >
              {row.account}
            </Button>
          ),
        },
        {
          id: "income",
          header: t("Revenue (CNY)"),
          cell: (row) => cell(row.business_income_cny),
        },
        {
          id: "cost",
          header: t("Upstream cost"),
          cell: (row) =>
            row.business_cost_cny ? `¥${row.business_cost_cny}` : "—",
        },
        {
          id: "profit",
          header: t("Gross profit (CNY)"),
          cell: (row) => cell(row.profit_cny),
        },
        {
          id: "status",
          header: t("Status"),
          cell: (row) => (
            <Badge variant={row.profit_cny ? "secondary" : "outline"}>
              {row.profit_cny ? t("Complete") : t("Incomplete")}
            </Badge>
          ),
        },
      ]}
    />
  );
  return (
    <SectionPageLayout>
      <SectionPageLayout.Title>
        {t("Daily reconciliation")}
      </SectionPageLayout.Title>
      <SectionPageLayout.Actions>
        <Button
          variant="outline"
          disabled={csv.isPending}
          onClick={() => csv.mutate(day)}
        >
          {t("Export CSV")}
        </Button>
        <Input
          type="date"
          aria-label={t("Date")}
          value={day}
          onChange={(e) => e.target.value && setDay(e.target.value)}
        />
        <Button
          variant="outline"
          onClick={() => {
            void report.refetch();
            if (tab === "alerts") void alerts.refetch();
            if (tab === "accounts") void balances.refetch();
          }}
        >
          {t("Refresh")}
        </Button>
      </SectionPageLayout.Actions>
      <SectionPageLayout.Content>
        {csv.isError && <p role="alert">{csv.error.message}</p>}
        {editing && (
          <StatementEditor
            day={day}
            statement={typeof editing === "object" ? editing : undefined}
            channelID={typeof editing === "number" ? editing : undefined}
            onClose={() => setEditing(null)}
          />
        )}
        <Tabs value={tab} onValueChange={(value) => setTab(String(value))}>
          <TabsList variant="line">
            <TabsTrigger value="overview">{t("Overview")}</TabsTrigger>
            <TabsTrigger value="wallet">{t("Wallet")}</TabsTrigger>
            <TabsTrigger value="channels">{t("Channels")}</TabsTrigger>
            <TabsTrigger value="accounts">
              {t("Account statements")}
            </TabsTrigger>
            <TabsTrigger value="alerts">{t("Alerts")}</TabsTrigger>
            <TabsTrigger value="settings">{t("Settings")}</TabsTrigger>
          </TabsList>
          {report.isError && <p role="alert">{report.error.message}</p>}
          {report.isPending && <p>{t("Loading...")}</p>}
          {data && (
            <>
              <TabsContent value="overview" className="space-y-4">
                <p className="text-muted-foreground text-sm">
                  {day} · {t("Beijing Time")} (UTC+8)
                </p>
                {partial && (
                  <div className="rounded-lg border border-amber-300/60 bg-amber-500/10 p-4 text-sm">
                    <p className="font-medium">
                      {t("Wallet coverage starts at {{time}}", {
                        time: dateTime(first),
                      })}
                    </p>
                    <Button
                      variant="link"
                      className="h-auto p-0"
                      onClick={() =>
                        setDay(
                          new Date((first + 8 * 3600) * 1000)
                            .toISOString()
                            .slice(0, 10),
                        )
                      }
                    >
                      {t("View first covered day")}
                    </Button>
                  </div>
                )}
                <div className="grid gap-4 lg:grid-cols-[1.4fr_1fr]">
                  <Card>
                    <CardHeader>
                      <CardTitle>{t("Reconciliation tasks")}</CardTitle>
                    </CardHeader>
                    <CardContent className="divide-y">
                      <div className="flex items-center justify-between gap-3 pb-3">
                        <div>
                          <p>{t("Unexplained credit")}</p>
                          <p className="text-muted-foreground text-sm tabular-nums">
                            {movements > 0 ? quotaUSD(excess) : "—"}
                          </p>
                        </div>
                        <Button
                          variant="outline"
                          onClick={() => setTab("wallet")}
                        >
                          {t("Details")}
                        </Button>
                      </div>
                      <div className="flex items-center justify-between gap-3 py-3">
                        <div>
                          <p>{t("Account statements")}</p>
                          <p className="text-muted-foreground text-sm">
                            {missing.length
                              ? missing.map((row) => row.account).join(", ")
                              : number(accounts.length)}
                          </p>
                        </div>
                        <Button
                          variant="outline"
                          onClick={() => setTab("accounts")}
                        >
                          {t("Details")}
                        </Button>
                      </div>
                      <div className="flex items-center justify-between gap-3 pt-3">
                        <p>{t("Alerts")}</p>
                        <Button
                          variant="outline"
                          onClick={() => setTab("alerts")}
                        >
                          {t("Details")}
                        </Button>
                      </div>
                    </CardContent>
                  </Card>
                  <Card>
                    <CardHeader>
                      <CardTitle>{t("Reconciliation coverage")}</CardTitle>
                    </CardHeader>
                    <CardContent className="grid gap-3 text-sm">
                      <p>
                        {t("Wallet")}{" "}
                        <b className="tabular-nums">
                          {movements
                            ? `${number(movements - pending)} / ${number(movements)}`
                            : "—"}
                        </b>
                      </p>
                      <p>
                        {t("Last checked")}{" "}
                        <b>
                          {dateTime(data.wallet_coverage?.last_checked_at ?? 0)}
                        </b>
                      </p>
                      <p>
                        {t("Account statements")}{" "}
                        <b>{number(accounts.length)}</b>
                      </p>
                      <p>
                        {t("Channels")} · {t("Account statements")}{" "}
                        <Button
                          variant="link"
                          onClick={() => setTab("channels")}
                        >
                          {number(withStatement)} /{" "}
                          {number(data.channels.length)}
                        </Button>
                      </p>
                    </CardContent>
                  </Card>
                </div>
                <Card className="border-slate-800 bg-slate-900 text-slate-50">
                  <CardHeader>
                    <CardTitle>
                      {t("Accounts with calculated profit")} ·{" "}
                      {number(data.totals?.covered_accounts ?? 0)}
                    </CardTitle>
                  </CardHeader>
                  <CardContent className="grid gap-3 sm:grid-cols-3">
                    {[
                      [t("Revenue (CNY)"), data.totals?.income_cny],
                      [
                        t("Upstream cost"),
                        data.totals?.business_cost_cny
                          ? `¥${data.totals.business_cost_cny}`
                          : "",
                      ],
                      [t("Gross profit (CNY)"), data.totals?.profit_cny],
                    ].map(([label, amount]) => (
                      <div key={label} className="rounded-lg bg-slate-800 p-4">
                        <p className="text-sm text-slate-200">{label}</p>
                        <p className="mt-1 text-2xl font-semibold tabular-nums">
                          {cell(amount ?? "")}
                        </p>
                      </div>
                    ))}
                  </CardContent>
                </Card>
                <Card>
                  <CardHeader>
                    <CardTitle>{t("Account statements")}</CardTitle>
                  </CardHeader>
                  <CardContent>{accountTable}</CardContent>
                </Card>
              </TabsContent>
              <TabsContent value="wallet">
                <div className="mb-4 grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
                  {[
                    [t("Unexplained credit"), quotaUSD(excess)],
                    [t("Unexplained debit"), quotaUSD(shortfall)],
                    [t("Wallet movements"), number(movements)],
                    [t("Pending"), number(pending)],
                  ].map(([label, value]) => (
                    <Card key={label}>
                      <CardHeader>
                        <CardTitle>{label}</CardTitle>
                      </CardHeader>
                      <CardContent className="text-2xl font-semibold tabular-nums">
                        {movements ? value : "—"}
                      </CardContent>
                    </Card>
                  ))}
                </div>
                <StaticDataTable
                  data={report.data.wallet ?? []}
                  emptyContent={empty}
                  getRowKey={(r) => r.status}
                  columns={[
                    {
                      id: "status",
                      header: t("Status"),
                      cell: (r) => r.status || t("Pending"),
                    },
                    {
                      id: "count",
                      header: t("Count"),
                      cell: (r) => formatNumber(r.count),
                    },
                    {
                      id: "excess",
                      header: t("Unexplained credit"),
                      cell: (r) => quotaUSD(r.excess),
                    },
                    {
                      id: "shortfall",
                      header: t("Unexplained debit"),
                      cell: (r) => quotaUSD(r.shortfall),
                    },
                  ]}
                />
                <WalletHistory
                  key={`${day}:${walletUser}`}
                  day={day}
                  initialUser={walletUser}
                  expanded
                  quotaPerUSD={quotaPerUSD}
                />
              </TabsContent>
              <TabsContent value="channels">
                <div className="mb-4 grid gap-3 sm:grid-cols-3">
                  {(
                    [
                      ["private_cost_cny", t("Private cost (CNY)")],
                      ["test_cost_cny", t("Test cost (CNY)")],
                      ["unassigned_cost_cny", t("Unassigned cost (CNY)")],
                    ] as const
                  ).map(([key, title]) => (
                    <Card key={key}>
                      <CardHeader>
                        <CardTitle>{title}</CardTitle>
                      </CardHeader>
                      <CardContent className="space-y-1 text-sm">
                        {accounts.length
                          ? accounts.map((row) => (
                              <div
                                key={row.id}
                                className="flex justify-between gap-2"
                              >
                                <span>{row.account}</span>
                                <b className="tabular-nums">{cell(row[key])}</b>
                              </div>
                            ))
                          : "—"}
                      </CardContent>
                    </Card>
                  ))}
                </div>
                <div className="mb-4">{accountTable}</div>
                <StaticDataTable
                  data={report.data.channels}
                  emptyContent={empty}
                  getRowKey={(r) => r.channel}
                  columns={[
                    {
                      id: "channel",
                      header: t("Channel"),
                      cell: (r) => (
                        <>
                          <span className="font-medium">
                            {data.channel_names?.[r.channel] ?? "—"}
                          </span>{" "}
                          <span className="text-muted-foreground">
                            #{r.channel}
                          </span>
                        </>
                      ),
                    },
                    {
                      id: "statement",
                      header: t("Account statements"),
                      cell: (r) => {
                        const entries = statementsByChannel.get(r.channel);
                        if (entries?.length) {
                          return entries
                            .map((entry) => entry.account)
                            .join(", ");
                        }
                        return (
                          <Button
                            variant="link"
                            onClick={() => setEditing(r.channel)}
                          >
                            {t("Add statement")}
                          </Button>
                        );
                      },
                    },
                    {
                      id: "source",
                      header: t("Source"),
                      cell: (r) => {
                        const sources = evidence.filter(
                          (row) => row.channel_id === r.channel,
                        );
                        if (!sources.length) return t("Not configured");
                        return sources
                          .map((row) => {
                            if (row.last_status?.startsWith("http_")) {
                              return (
                                row.account +
                                " · HTTP " +
                                row.last_status.slice(5)
                              );
                            }
                            if (row.status === "subscription_reported" && row.last_reading) {
                              return `${row.account} · ${t("Subscription")} · ${t("Usage")} ${formatReconciliationUSD(Number(row.last_reading.amount), locale)} · ${dateTime(row.last_reading.observed_at)}`;
                            }
                            if (row.status === "measured_usage") {
                              return (
                                row.account +
                                " · " +
                                row.usage +
                                " " +
                                (row.closing?.unit ?? "")
                              );
                            }
                            if (row.status === "confirm_net_credits") {
                              return (
                                row.account +
                                " · " +
                                t("Net credits") +
                                " · " +
                                t("Pending")
                              );
                            }
                            return `${row.account} · ${t("Incomplete")}`;
                          })
                          .join(", ");
                      },
                    },
                    {
                      id: "requests",
                      header: t("Requests"),
                      cell: (r) => formatNumber(r.requests),
                    },
                    {
                      id: "quota",
                      header: `${t("Quota")} (USD)`,
                      cell: (r) => quotaUSD(r.charge_quota),
                    },
                    {
                      id: "tests",
                      header: t("Channel tests"),
                      cell: (r) => formatNumber(r.test_requests),
                    },
                    {
                      id: "test_quota",
                      header: `${t("Test quota")} (USD)`,
                      cell: (r) => quotaUSD(r.test_quota),
                    },
                    {
                      id: "errors",
                      header: t("Errors"),
                      cell: (r) => formatNumber(r.errors),
                    },
                  ]}
                />
              </TabsContent>
              <TabsContent value="accounts">
                <Card className="mb-4">
                  <CardHeader>
                    <CardTitle>
                      {t("Channels")} · {t("Balance")}
                    </CardTitle>
                  </CardHeader>
                  <CardContent>
                    {balances.isPending && <p>{t("Loading...")}</p>}
                    {balances.isError && (
                      <p role="alert">{balances.error.message}</p>
                    )}
                    <StaticDataTable
                      data={balances.data?.channels ?? []}
                      emptyContent={empty}
                      getRowKey={(row) => row.id}
                      columns={[
                        {
                          id: "channel",
                          header: t("Channel"),
                          cell: (row) => `${row.name} #${row.id}`,
                        },
                        {
                          id: "balance",
                          header: t("Balance"),
                          cell: (row) => {
                            const snap = snapshots.get(row.id);
                            if (
                              snap &&
                              snap.observed_at >= row.balance_updated_time
                            ) {
                              return snap.status === "observed" &&
                                snap.amount != null
                                ? formatReconciliationUSD(
                                    Number(snap.amount),
                                    locale,
                                  )
                                : t("Unavailable");
                            }
                            if (!row.balance_updated_time || !row.unit) {
                              return t("Unavailable");
                            }
                            return row.unit === "USD"
                              ? formatReconciliationUSD(row.balance, locale)
                              : `${number(row.balance)} ${row.unit}`;
                          },
                        },
                        {
                          id: "time",
                          header: t("Last updated"),
                          cell: (row) =>
                            dateTime(
                              Math.max(
                                row.balance_updated_time,
                                snapshots.get(row.id)?.observed_at ?? 0,
                              ),
                            ),
                        },
                        {
                          id: "statement-balance",
                          header: `${t("Account statements")} · ${t("Closing balance")}`,
                          cell: (row) => {
                            const statements = accounts.filter((account) =>
                              account.channels
                                .split(",")
                                .some((id) => Number(id.trim()) === row.id),
                            );
                            if (statements.length !== 1) return "—";
                            const statement = statements[0];
                            return statement.unit.toUpperCase() === "USD"
                              ? formatReconciliationUSD(
                                  Number(statement.closing),
                                  locale,
                                )
                              : `${statement.closing} ${statement.unit}`;
                          },
                        },
                        {
                          id: "refresh",
                          header: t("Refresh"),
                          cell: (row) => (
                            <div>
                              <Button
                                size="sm"
                                variant="outline"
                                disabled={refreshBalance.isPending}
                                onClick={() => refreshBalance.mutate(row.id)}
                              >
                                {t("Refresh")}
                              </Button>
                              {refreshBalance.isError &&
                                refreshBalance.variables === row.id && (
                                  <p
                                    role="alert"
                                    className="mt-1 max-w-64 whitespace-normal"
                                  >
                                    {t("Failed to query balance")}
                                  </p>
                                )}
                            </div>
                          ),
                        },
                      ]}
                    />
                  </CardContent>
                </Card>
                {!!report.data.upstream_evidence?.length && (
                  <StaticDataTable
                    data={report.data.upstream_evidence}
                    getRowKey={(row) => row.account}
                    emptyContent={empty}
                    columns={[
                      {
                        id: "account",
                        header: t("Account"),
                        cell: (r) => r.account,
                      },
                      ...(["opening", "closing"] as const).map((key) => ({
                        id: key,
                        header:
                          key === "opening"
                            ? t("Opening balance")
                            : t("Closing balance"),
                        cell: (r: Evidence) => {
                          const reading = r[key];
                          if (!reading) return "—";
                          const when = new Date(reading.observed_at * 1000);
                          return (
                            <div>
                              {reading.amount} {reading.unit}
                              <time
                                className="text-muted-foreground block text-xs"
                                dateTime={when.toISOString()}
                              >
                                {when.toLocaleString("sv-SE", {
                                  timeZone: "Asia/Shanghai",
                                })}{" "}
                                UTC+8
                              </time>
                            </div>
                          );
                        },
                      })),
                      {
                        id: "usage",
                        header: t("Usage"),
                        cell: (r) => r.usage ?? "—",
                      },
                      {
                        id: "status",
                        header: t("Status"),
                        cell: (r) => {
                          switch (r.status) {
                            case "confirm_net_credits":
                              return `${t("Net credits")} · ${t("Pending")}`;
                            case "counter_reset":
                              return `${t("Usage")} · ${t("Reset")}`;
                            case "source_changed":
                              return `${t("Source")} · ${t("Changed")}`;
                            case "measured_usage":
                              return t("Success");
                            default:
                              return t("Incomplete");
                          }
                        },
                      },
                    ]}
                  />
                )}
                <Button
                  size="sm"
                  className="mb-3"
                  onClick={() => setEditing("new")}
                >
                  {t("Add statement")}
                </Button>
                <StaticDataTable
                  data={report.data.accounts}
                  emptyContent={empty}
                  getRowKey={(r) => r.id}
                  columns={[
                    {
                      id: "account",
                      header: t("Account"),
                      cell: (r) => (
                        <Button
                          variant="link"
                          onClick={() => setHistoryAccount(r.account)}
                        >
                          {r.account}
                        </Button>
                      ),
                    },
                    {
                      id: "usage",
                      header: t("Usage"),
                      cell: (r) => `${r.usage} ${r.unit}`,
                    },
                    {
                      id: "income",
                      header: t("Revenue (CNY)"),
                      cell: (r) => cell(r.business_income_cny),
                    },
                    {
                      id: "cost",
                      header: t("Upstream cost"),
                      cell: (r) => (r.cost_cny ? `¥${r.cost_cny}` : "—"),
                    },
                    {
                      id: "profit",
                      header: t("Gross profit (CNY)"),
                      cell: (r) => cell(r.profit_cny),
                    },
                    {
                      id: "evidence",
                      header: t("Source"),
                      cell: (r) => r.evidence,
                    },
                  ]}
                />
                {historyAccount && (
                  <Card className="mt-4">
                    <CardHeader>
                      <CardTitle>
                        {historyAccount} · {t("Statement history")}
                      </CardTitle>
                    </CardHeader>
                    <CardContent>
                      {history.isError && (
                        <p role="alert">{history.error.message}</p>
                      )}
                      {history.isPending && <p>{t("Loading...")}</p>}
                      <StaticDataTable
                        data={history.data?.rows ?? []}
                        emptyContent={empty}
                        getRowKey={(row) => row.id}
                        columns={[
                          {
                            id: "version",
                            header: t("Version"),
                            cell: (row) => row.revision,
                          },
                          {
                            id: "time",
                            header: t("Time"),
                            cell: (row) => dateTime(row.created_at),
                          },
                          {
                            id: "operator",
                            header: t("Operator"),
                            cell: (row) => row.operator_id || "—",
                          },
                          {
                            id: "evidence",
                            header: t("Statement reference"),
                            cell: (row) => row.evidence,
                          },
                          {
                            id: "opening",
                            header: t("Opening balance"),
                            cell: (row) => row.opening,
                          },
                          {
                            id: "closing",
                            header: t("Closing balance"),
                            cell: (row) => row.closing,
                          },
                          {
                            id: "net",
                            header: t("Net credits"),
                            cell: (row) => row.net_credit,
                          },
                          {
                            id: "cost",
                            header: t("Unit cost (CNY)"),
                            cell: (row) => cell(row.unit_cost_cny),
                          },
                        ]}
                      />
                      {selectedStatement && (
                        <Button
                          className="mt-3"
                          onClick={() => setEditing(selectedStatement)}
                        >
                          {t("Edit")}
                        </Button>
                      )}
                    </CardContent>
                  </Card>
                )}
              </TabsContent>
            </>
          )}
          <TabsContent value="alerts">
            {reviewing && (
              <ConfirmDialog
                open
                title={`${t("Alerts")} #${reviewing.id}`}
                desc={`${t("User ID")} ${reviewing.user_id} · ${t("Difference")} ${quotaUSD(reviewing.difference)}`}
                onOpenChange={(open) => {
                  if (!open && !review.isPending) setReviewing(null);
                }}
                confirmText={t("Save changes")}
                disabled={!note.trim()}
                isLoading={review.isPending}
                handleConfirm={() => review.mutate(reviewing.id)}
              >
                <Label htmlFor="review-outcome">{t("Status")}</Label>
                <NativeSelect
                  id="review-outcome"
                  value={outcome}
                  disabled={review.isPending}
                  onChange={(e) => setOutcome(e.target.value)}
                >
                  <NativeSelectOption value="resolved">
                    {t("Completed")}
                  </NativeSelectOption>
                  <NativeSelectOption value="dismissed">
                    {t("Ignore")}
                  </NativeSelectOption>
                </NativeSelect>
                <Label htmlFor="review-note">{t("Reason")}</Label>
                <Textarea
                  id="review-note"
                  maxLength={512}
                  required
                  disabled={review.isPending}
                  value={note}
                  onChange={(e) => setNote(e.target.value)}
                />
                {review.isError && <p role="alert">{review.error.message}</p>}
              </ConfirmDialog>
            )}
            <div className="mb-3 flex flex-wrap gap-2">
              <NativeSelect
                aria-label={t("Status")}
                value={alertFilter}
                onChange={(event) => setAlertFilter(event.target.value)}
              >
                <NativeSelectOption value="open">
                  {t("Pending")}
                </NativeSelectOption>
                <NativeSelectOption value="">{t("All")}</NativeSelectOption>
                <NativeSelectOption value="info">
                  {t("Daily summary")}
                </NativeSelectOption>
              </NativeSelect>
              <Button variant="outline" onClick={() => setTab("settings")}>
                {t("Settings")}
              </Button>
            </div>
            {alerts.isError && <p role="alert">{alerts.error.message}</p>}
            {alerts.isPending && <p>{t("Loading...")}</p>}
            {alerts.data && (
              <div className="grid items-start gap-4 xl:grid-cols-[1.2fr_1fr]">
                <StaticDataTable
                  data={alerts.data.rows ?? []}
                  emptyContent={empty}
                  getRowKey={(r) => r.id}
                  columns={[
                    {
                      id: "id",
                      header: "ID",
                      cell: (r) => (
                        <Button variant="link" onClick={() => setAlertID(r.id)}>
                          #{r.id}
                        </Button>
                      ),
                    },
                    {
                      id: "user",
                      header: t("User ID"),
                      cell: (r) => r.user_id,
                    },
                    {
                      id: "reason",
                      header: t("Reason"),
                      cell: (r) => r.reason,
                    },
                    {
                      id: "review",
                      header: t("Status"),
                      cell: (r) => {
                        if (r.review_status === "open") {
                          return (
                            <Button
                              variant="link"
                              onClick={() => {
                                review.reset();
                                setReviewing(r);
                                setNote("");
                                setOutcome("resolved");
                              }}
                            >
                              {t("Pending")}
                            </Button>
                          );
                        }
                        if (!r.reviewed_at) {
                          return reviewStatus(r.review_status);
                        }
                        return (
                          <div>
                            {r.review_status === "resolved"
                              ? t("Completed")
                              : t("Ignore")}{" "}
                            · {t("Operator")} #{r.reviewed_by}
                            <p className="break-words">{r.review_note}</p>
                          </div>
                        );
                      },
                    },
                    {
                      id: "difference",
                      header: t("Difference"),
                      cell: (r) => (r.user_id ? quotaUSD(r.difference) : "—"),
                    },
                    {
                      id: "delivery",
                      header: t("Email status"),
                      cell: (r) => (
                        <Badge variant="outline">
                          {deliveryStatus(r.delivery)}
                        </Badge>
                      ),
                    },
                    {
                      id: "recipient",
                      header: t("Recipient"),
                      cell: (r) => cell(r.recipient),
                    },
                  ]}
                />
                {selectedAlert && (
                  <Card>
                    <CardHeader>
                      <CardTitle>
                        {t("Alerts")} #{selectedAlert.id}
                      </CardTitle>
                    </CardHeader>
                    <CardContent className="grid gap-3 text-sm">
                      <p>
                        {dateTime(selectedAlert.created_at)} ·{" "}
                        {reviewStatus(selectedAlert.review_status)}
                      </p>
                      <p>
                        {t("Difference")}{" "}
                        <b>
                          {selectedAlert.user_id
                            ? quotaUSD(selectedAlert.difference)
                            : "—"}
                        </b>
                      </p>
                      <p>
                        {t("Recipient")} <b>{cell(selectedAlert.recipient)}</b>
                      </p>
                      <p>
                        {t("Email status")}{" "}
                        <Badge variant="outline">
                          {deliveryStatus(selectedAlert.delivery)}
                        </Badge>
                      </p>
                      <p>
                        {t("Delivery attempts")}{" "}
                        <b>{number(selectedAlert.attempts)}</b>
                      </p>
                      <p>
                        {t("Sent at")}{" "}
                        <b>{dateTime(selectedAlert.delivered_at)}</b>
                      </p>
                      {selectedAlert.delivery === "retry" && (
                        <p>
                          {t("Next retry")}{" "}
                          <b>{dateTime(selectedAlert.next_attempt)}</b>
                        </p>
                      )}
                      {selectedAlert.reviewed_at > 0 && (
                        <p>
                          {t("Operator")} #{selectedAlert.reviewed_by} ·{" "}
                          {dateTime(selectedAlert.reviewed_at)} ·{" "}
                          {selectedAlert.review_note}
                        </p>
                      )}
                      {selectedAlert.user_id > 0 && (
                        <Button
                          variant="outline"
                          className="w-fit"
                          onClick={() => {
                            setWalletUser(String(selectedAlert.user_id));
                            setTab("wallet");
                          }}
                        >
                          {t("Wallet")} · #{selectedAlert.user_id}
                        </Button>
                      )}
                    </CardContent>
                  </Card>
                )}
              </div>
            )}
          </TabsContent>
          <TabsContent value="settings" className="grid gap-4 lg:grid-cols-2">
            {tab === "settings" && (
              <>
                <Card>
                  <CardHeader>
                    <CardTitle>{t("Sources")}</CardTitle>
                  </CardHeader>
                  <CardContent>
                    <SourceSettings />
                  </CardContent>
                </Card>
                <Card>
                  <CardHeader>
                    <CardTitle>{t("Email notification")}</CardTitle>
                  </CardHeader>
                  <CardContent>
                    <RecipientSettings />
                  </CardContent>
                </Card>
              </>
            )}
          </TabsContent>
        </Tabs>
      </SectionPageLayout.Content>
    </SectionPageLayout>
  );
}
