import { useState } from "react";
import { Check, Fingerprint, KeyRound, Lock, Send, ShieldCheck, Sparkles, Timer } from "lucide-react";
import { LogoMark } from "./BrandMark";
import { Alert, AlertDescription } from "./ui/alert";
import { Button } from "./ui/button";
import { CardContent, CardDescription, CardTitle } from "./ui/card";
import { Input } from "./ui/input";
import { Label } from "./ui/label";
import { Skeleton } from "./ui/skeleton";

function AuthShell({ children }: { children: React.ReactNode }) {
  return (
    <div className="grid min-h-dvh bg-background md:grid-cols-2">
      {/* Architectural brand panel */}
      <aside className="relative overflow-hidden bg-slate-950 px-6 pb-20 pt-10 text-slate-50 sm:px-10 md:flex md:flex-col md:justify-between md:px-14 md:pb-14 md:pt-12">
        {/* Subtle architectural grid & top indigo radiance */}
        <div
          aria-hidden
          className="pointer-events-none absolute inset-0 opacity-[0.14]"
          style={{
            backgroundImage:
              "linear-gradient(to right, rgba(255,255,255,0.16) 1px, transparent 1px), linear-gradient(to bottom, rgba(255,255,255,0.16) 1px, transparent 1px)",
            backgroundSize: "48px 48px",
          }}
        />
        <div
          aria-hidden
          className="pointer-events-none absolute -left-24 -top-24 h-96 w-96 rounded-full bg-indigo-500/25 blur-3xl"
        />
        <div
          aria-hidden
          className="pointer-events-none absolute -bottom-24 right-0 h-80 w-80 rounded-full bg-sky-500/15 blur-3xl"
        />

        <div className="relative flex items-center gap-2.5">
          <div className="flex h-9 w-9 items-center justify-center rounded-xl bg-white/10 ring-1 ring-white/15">
            <LogoMark className="h-5 w-5 text-white" />
          </div>
          <span className="font-display text-lg font-extrabold tracking-tight text-white">Nimbus</span>
        </div>

        <div className="relative mt-10 max-w-md md:mt-0">
          <p className="text-xs font-semibold uppercase tracking-[0.14em] text-indigo-300">
            Personal Cloud Workspace
          </p>
          <h1 className="mt-3 font-display text-3xl font-extrabold leading-[1.08] tracking-tight text-white sm:text-4xl lg:text-[44px]">
            Your cloud,
            <br />
            under your control.
          </h1>
          <p className="mt-4 text-[15px] leading-relaxed text-slate-300">
            A private drive backed by your own Telegram storage channels — fast streaming, browser media editing, and S3 access from anywhere.
          </p>

          <ul className="mt-8 hidden gap-3.5 border-t border-white/10 pt-6 text-sm text-slate-200 md:grid">
            {[
              { icon: Lock, text: "Zero third-party storage — keys stay on your server" },
              { icon: Sparkles, text: "Stream, preview, fetch, and trim media in the browser" },
              { icon: ShieldCheck, text: "Passkeys, TOTP, IP guard, and isolated S3 buckets" },
            ].map((item) => (
              <li key={item.text} className="flex items-center gap-3">
                <span className="grid h-7 w-7 shrink-0 place-items-center rounded-lg bg-white/[0.08] text-indigo-300 ring-1 ring-white/10">
                  <item.icon className="h-3.5 w-3.5" />
                </span>
                <span>{item.text}</span>
              </li>
            ))}
          </ul>
        </div>

        <p className="relative mt-10 hidden text-xs text-slate-400 md:block">
          Self-hosted &amp; private by design · Backed by your own Telegram account
        </p>
      </aside>

      {/* Form column */}
      <main className="relative -mt-8 flex flex-1 flex-col rounded-t-[2rem] bg-background px-5 pb-10 pt-8 sm:px-8 md:mt-0 md:items-center md:justify-center md:rounded-none md:px-12 md:py-12">
        <div className="mx-auto w-full max-w-[400px]">
          <div className="grid gap-5">{children}</div>
          <p className="mt-8 text-center text-xs leading-relaxed text-muted-foreground md:hidden">
            Self-hosted &amp; private by design · Backed by your own Telegram account
          </p>
        </div>
      </main>
    </div>
  );
}

function AuthError({ message }: { message: string }) {
  const text = /[.!?]$/.test(message.trim()) ? message : `${message}.`;
  return (
    <Alert variant="destructive">
      <AlertDescription>
        {text}{" "}
        <span className="opacity-80">Check the server is running, then try again.</span>
      </AlertDescription>
    </Alert>
  );
}

type AccessProps = {
  value: string;
  busy: boolean;
  error: string;
  showAdvanced?: boolean;
  showPasskey?: boolean;
  showTotp?: boolean;
  onChange: (v: string) => void;
  onSubmit: () => void;
  onPasskey?: () => void;
  onTotp?: (code: string) => void;
};

export function AccessKeyScreen(props: AccessProps) {
  const [totpCode, setTotpCode] = useState("");
  if (!props.showAdvanced) {
    return (
      <AuthShell>
        <div className="grid gap-2.5 pt-2">
          <Skeleton className="h-5 w-2/3" />
          <Skeleton className="h-4 w-1/2" />
          <Skeleton className="mt-2 h-10 w-full" />
        </div>
      </AuthShell>
    );
  }

  return (
    <AuthShell>
      <div className="flex h-11 w-11 items-center justify-center rounded-xl bg-primary/10 text-primary ring-1 ring-primary/20">
        <KeyRound className="h-5 w-5" />
      </div>
      <div>
        <CardTitle className="font-display text-2xl font-extrabold tracking-tight">Welcome back</CardTitle>
        <CardDescription className="mt-2 leading-relaxed">
          For private servers, the key lives in{" "}
          <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-[12px] text-foreground">
            data/access.secret
          </code>{" "}
          on the server.
          <span className="mt-1 block">
            On mobile, append{" "}
            <code className="whitespace-nowrap rounded bg-muted px-1.5 py-0.5 font-mono text-[12px] text-foreground">
              ?access=…
            </code>{" "}
            to the URL.
          </span>
        </CardDescription>
      </div>
      <CardContent className="grid gap-3.5 p-0 pt-1">
        <div className="grid gap-1.5">
          <Label htmlFor="access-key">Access key</Label>
          <Input
            id="access-key"
            type="password"
            value={props.value}
            onChange={(e) => props.onChange(e.target.value)}
            placeholder="Paste your access key"
            autoComplete="off"
            autoFocus
            onKeyDown={(e) => {
              if (e.key === "Enter" && props.value.trim()) props.onSubmit();
            }}
          />
        </div>
        <Button className="h-10" disabled={props.busy || !props.value.trim()} onClick={props.onSubmit}>
          {props.busy ? "Unlocking…" : "Unlock Nimbus"}
        </Button>
        {props.showPasskey && props.onPasskey && (
          <Button variant="outline" className="h-10" disabled={props.busy} onClick={props.onPasskey}>
            <Fingerprint className="h-4 w-4" />
            Sign in with passkey
          </Button>
        )}
        {props.showTotp && props.onTotp && (
          <div className="grid gap-2 border-t border-border/70 pt-4">
            <Label htmlFor="totp-code">Authenticator code</Label>
            <div className="flex gap-2">
              <Input
                id="totp-code"
                inputMode="numeric"
                autoComplete="one-time-code"
                placeholder="6-digit code"
                value={totpCode}
                onChange={(e) => setTotpCode(e.target.value.replace(/\D/g, "").slice(0, 6))}
                onKeyDown={(e) => {
                  if (e.key === "Enter" && totpCode.length === 6) props.onTotp?.(totpCode);
                }}
              />
              <Button
                variant="outline"
                disabled={props.busy || totpCode.length !== 6}
                onClick={() => props.onTotp?.(totpCode)}
              >
                <Timer className="h-4 w-4" />
                Verify
              </Button>
            </div>
            <p className="text-xs text-muted-foreground">
              Enabled a passkey or authenticator in Settings? Use it here instead of the access key.
            </p>
          </div>
        )}
        {props.error && <AuthError message={props.error} />}
      </CardContent>
    </AuthShell>
  );
}

type SetupProps = {
  apiId: string;
  apiHash: string;
  busy: boolean;
  error: string;
  onApiId: (v: string) => void;
  onApiHash: (v: string) => void;
  onSave: () => void;
};

export function SetupScreen(props: SetupProps) {
  return (
    <AuthShell>
      <div className="flex h-11 w-11 items-center justify-center rounded-xl bg-primary/10 text-primary ring-1 ring-primary/20">
        <Check className="h-5 w-5" />
      </div>
      <div>
        <CardTitle className="font-display text-2xl font-extrabold tracking-tight">Connect Telegram</CardTitle>
        <CardDescription className="mt-2 leading-relaxed">
          One-time setup. Get credentials from{" "}
          <a
            className="font-medium text-primary underline-offset-4 hover:underline"
            href="https://my.telegram.org/apps"
            target="_blank"
            rel="noreferrer"
          >
            my.telegram.org/apps
          </a>{" "}
          — or set them in your server{" "}
          <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-[12px] text-foreground">.env</code> to skip this.
        </CardDescription>
      </div>
      <CardContent className="grid gap-3.5 p-0 pt-1">
        <div className="grid gap-1.5">
          <Label htmlFor="api-id">API ID</Label>
          <Input
            id="api-id"
            value={props.apiId}
            onChange={(e) => props.onApiId(e.target.value)}
            placeholder="12345678"
            inputMode="numeric"
            autoComplete="off"
          />
        </div>
        <div className="grid gap-1.5">
          <Label htmlFor="api-hash">API Hash</Label>
          <Input
            id="api-hash"
            value={props.apiHash}
            onChange={(e) => props.onApiHash(e.target.value)}
            placeholder="Paste your api_hash"
            autoComplete="off"
          />
        </div>
        <Button className="h-10" disabled={props.busy || !props.apiId || !props.apiHash} onClick={props.onSave}>
          {props.busy ? "Connecting…" : "Continue"}
        </Button>
        {props.error && <AuthError message={props.error} />}
      </CardContent>
    </AuthShell>
  );
}

type LoginProps = {
  phone: string;
  code: string;
  password: string;
  phoneCodeHash: string;
  need2fa: boolean;
  busy: boolean;
  error: string;
  onPhone: (v: string) => void;
  onCode: (v: string) => void;
  onPassword: (v: string) => void;
  onSendCode: () => void;
  onSignIn: () => void;
  onChangeNumber: () => void;
};

export function LoginScreen(props: LoginProps) {
  const codeStep = Boolean(props.phoneCodeHash);

  return (
    <AuthShell>
      <div className="flex h-11 w-11 items-center justify-center rounded-xl bg-sky-500/12 text-sky-600 ring-1 ring-sky-500/20 dark:bg-sky-400/15 dark:text-sky-400">
        <Send className="h-5 w-5" />
      </div>
      <div>
        <CardTitle className="font-display text-2xl font-extrabold tracking-tight">Sign in with Telegram</CardTitle>
        <CardDescription className="mt-2 leading-relaxed">
          {codeStep
            ? "We sent you a login code in Telegram — enter it below. Your session stays on this server."
            : "Your phone number is your key — Telegram sends a login code and this server stores the session."}
        </CardDescription>
      </div>
      <CardContent className="grid gap-3.5 p-0 pt-1">
        <div className="grid gap-1.5">
          <Label htmlFor="phone">Phone number</Label>
          <Input
            id="phone"
            value={props.phone}
            onChange={(e) => props.onPhone(e.target.value)}
            placeholder="+1 555 123 4567"
            inputMode="tel"
            autoComplete="tel"
            autoFocus={!codeStep}
            disabled={codeStep}
            onKeyDown={(e) => {
              if (!codeStep && e.key === "Enter" && props.phone.trim()) props.onSendCode();
            }}
          />
        </div>
        {!codeStep ? (
          <Button
            className="h-10 bg-sky-600 text-white hover:bg-sky-700 dark:bg-sky-500 dark:hover:bg-sky-400 dark:text-slate-950"
            disabled={props.busy || !props.phone.trim()}
            onClick={props.onSendCode}
          >
            <Send className="h-4 w-4" /> {props.busy ? "Sending…" : "Send login code"}
          </Button>
        ) : (
          <>
            <div className="grid gap-1.5">
              <Label htmlFor="code">Login code</Label>
              <Input
                id="code"
                value={props.code}
                onChange={(e) => props.onCode(e.target.value)}
                placeholder="12345"
                inputMode="numeric"
                autoComplete="one-time-code"
                autoFocus
                onKeyDown={(e) => {
                  if (e.key === "Enter" && props.code.trim()) props.onSignIn();
                }}
              />
            </div>
            {props.need2fa && (
              <div className="grid gap-1.5">
                <Label htmlFor="pwd">2FA password</Label>
                <Input
                  id="pwd"
                  type="password"
                  value={props.password}
                  onChange={(e) => props.onPassword(e.target.value)}
                  autoComplete="current-password"
                />
              </div>
            )}
            <Button
              className="h-10 bg-sky-600 text-white hover:bg-sky-700 dark:bg-sky-500 dark:hover:bg-sky-400 dark:text-slate-950"
              disabled={props.busy || !props.code.trim()}
              onClick={props.onSignIn}
            >
              {props.busy ? "Checking…" : "Continue"}
            </Button>
            <Button variant="ghost" disabled={props.busy} onClick={props.onChangeNumber}>
              Use a different number
            </Button>
          </>
        )}
        {props.error && <AuthError message={props.error} />}
      </CardContent>
    </AuthShell>
  );
}

export function BootScreen() {
  return (
    <div className="grid min-h-dvh place-items-center bg-background">
      <div className="flex items-center gap-2.5 text-muted-foreground">
        <LogoMark className="h-6 w-6 animate-pulse text-primary" />
        <span className="font-display text-sm font-semibold tracking-tight">Nimbus</span>
      </div>
    </div>
  );
}
