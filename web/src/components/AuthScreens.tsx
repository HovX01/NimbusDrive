import { useState } from "react";
import { Check, Fingerprint, KeyRound, Send, Timer } from "lucide-react";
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
      {/* Brand panel — indigo hero on mobile, full-height split panel on desktop. */}
      <aside className="relative overflow-hidden bg-primary px-6 pb-20 pt-10 text-primary-foreground sm:px-10 md:flex md:flex-col md:justify-between md:px-12 md:pb-12 md:pt-12">
        <div aria-hidden className="absolute -right-24 -top-24 h-72 w-72 rounded-full bg-white/10" />
        <div aria-hidden className="absolute -bottom-32 -left-16 h-80 w-80 rounded-full bg-white/10" />
        <LogoMark className="absolute -bottom-8 -right-4 h-56 w-56 text-white/10" />
        <div className="relative flex items-center gap-2.5">
          <LogoMark className="h-8 w-8 shrink-0 text-white" />
          <span className="font-display text-xl font-extrabold tracking-tight">Nimbus</span>
        </div>
        <div className="relative mt-8 md:mt-0">
          <h1 className="font-display text-[28px] font-extrabold leading-[1.05] tracking-tight sm:text-4xl md:text-5xl">
            Your cloud,
            <br />
            at home.
          </h1>
          <p className="mt-3 max-w-sm text-[15px] leading-relaxed text-white/80">
            A personal drive backed by your own Telegram account — always on, private, and yours.
          </p>
          <ul className="mt-8 hidden max-w-sm gap-3.5 text-[15px] md:grid">
            {[
              "No desktop app needed — open it anywhere",
              "Your keys stay on your server",
              "Share, fetch and edit media in the browser",
            ].map((f) => (
              <li key={f} className="flex items-center gap-2.5">
                <span className="grid h-6 w-6 shrink-0 place-items-center rounded-full bg-white/15">
                  <Check className="h-3.5 w-3.5" />
                </span>
                {f}
              </li>
            ))}
          </ul>
        </div>
        <p className="relative mt-10 hidden text-sm text-white/60 md:block">
          Private by design — your files live in your own Telegram channels.
        </p>
      </aside>

      {/* Form panel — bottom sheet on mobile, centered column on desktop. */}
      <main className="relative -mt-8 flex flex-1 flex-col rounded-t-[2rem] bg-background px-5 pb-10 pt-7 sm:px-8 md:mt-0 md:items-center md:justify-center md:rounded-none md:py-12">
        <div className="mx-auto w-full max-w-[400px]">
          <div className="grid gap-4">{children}</div>
          <p className="mt-8 text-center text-xs leading-relaxed text-muted-foreground md:hidden">
            Private by design — your files live in your own Telegram channels.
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
        <div className="grid gap-2 pt-2">
          <Skeleton className="h-4 w-3/4" />
          <Skeleton className="h-4 w-1/2" />
        </div>
      </AuthShell>
    );
  }

  return (
    <AuthShell>
      <div className="flex h-11 w-11 items-center justify-center rounded-xl bg-primary text-primary-foreground shadow-sm">
        <KeyRound className="h-5 w-5" />
      </div>
      <div>
        <CardTitle className="font-display text-[26px] font-extrabold">Welcome back</CardTitle>
        <CardDescription className="mt-2 leading-relaxed">
          For private servers, the key lives in <code className="rounded bg-muted px-1 py-0.5 font-mono text-[12px] text-foreground">data/access.secret</code> on the server.
          <span className="mt-1 block">On mobile, use <code className="whitespace-nowrap rounded bg-muted px-1 py-0.5 font-mono text-[12px] text-foreground">?access=…</code> in the link.</span>
        </CardDescription>
      </div>
      <CardContent className="grid gap-3 p-0 pt-2">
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
        <Button disabled={props.busy || !props.value.trim()} onClick={props.onSubmit}>
          {props.busy ? "Unlocking…" : "Unlock Nimbus"}
        </Button>
        {props.showPasskey && props.onPasskey && (
          <Button variant="outline" disabled={props.busy} onClick={props.onPasskey}>
            <Fingerprint className="mr-2 h-4 w-4" />
            Sign in with passkey
          </Button>
        )}
        {props.showTotp && props.onTotp && (
          <div className="grid gap-1.5 border-t border-border/60 pt-3">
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
                <Timer className="mr-2 h-4 w-4" />
                Verify
              </Button>
            </div>
            <p className="text-xs text-muted-foreground">
              Enabled a passkey or authenticator in Settings? Use it here instead of the access key.
            </p>
          </div>
        )}
        {props.error && (
          <AuthError message={props.error} />
        )}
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
      <div>
        <CardTitle className="font-display text-[26px] font-extrabold">Connect Telegram</CardTitle>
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
          — or set them in your server <code className="rounded bg-muted px-1 py-0.5 text-[12px]">.env</code> to skip this.
        </CardDescription>
      </div>
      <CardContent className="grid gap-3 p-0 pt-2">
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
        <Button disabled={props.busy || !props.apiId || !props.apiHash} onClick={props.onSave}>
          {props.busy ? "Connecting…" : "Continue"}
        </Button>
        {props.error && (
          <AuthError message={props.error} />
        )}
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
      <div className="flex h-11 w-11 items-center justify-center rounded-xl bg-[#229ED9] text-white shadow-[0_8px_24px_-8px_oklch(0.65_0.12_235/0.9)]">
        <Send className="h-5 w-5" />
      </div>
      <div>
        <CardTitle className="font-display text-[26px] font-extrabold">Sign in with Telegram</CardTitle>
        <CardDescription className="mt-2 leading-relaxed">
          {codeStep
            ? "We sent you a code in Telegram — enter it below. Your session stays on this server."
            : "Your phone number is your key — Telegram sends the code, this server keeps the session. No extra password."}
        </CardDescription>
      </div>
      <CardContent className="grid gap-3 p-0 pt-2">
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
          />
        </div>
        {!codeStep ? (
          <Button
            className="bg-[#229ED9] hover:bg-[#1d8fc4]"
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
              className="bg-[#229ED9] hover:bg-[#1d8fc4]"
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
        {props.error && (
          <AuthError message={props.error} />
        )}
      </CardContent>
    </AuthShell>
  );
}

export function BootScreen() {
  return (
    <AuthShell>
      <div className="grid gap-2 pt-2">
        <Skeleton className="h-4 w-3/4" />
        <Skeleton className="h-4 w-1/2" />
      </div>
    </AuthShell>
  );
}
