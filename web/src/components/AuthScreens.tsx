import { useState } from "react";
import { Fingerprint, KeyRound, Send, Timer } from "lucide-react";
import { BrandMark } from "./BrandMark";
import { Alert, AlertDescription } from "./ui/alert";
import { Button } from "./ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "./ui/card";
import { Input } from "./ui/input";
import { Label } from "./ui/label";
import { Skeleton } from "./ui/skeleton";

function AuthShell({ children }: { children: React.ReactNode }) {
  return (
    <div className="relative grid min-h-full place-items-center overflow-hidden px-4 py-10">
      {/* Vault door glow — the one drenched moment before you are inside. */}
      <div
        aria-hidden
        className="pointer-events-none absolute left-1/2 top-1/2 h-[560px] w-[560px] -translate-x-1/2 -translate-y-1/2 rounded-full opacity-70"
        style={{
          background:
            "radial-gradient(closest-side, oklch(0.72 0.135 222 / 0.2), oklch(0.55 0.16 292 / 0.1) 55%, transparent 75%)",
        }}
      />
      <div className="relative w-full max-w-[440px]">
        <Card className="vault-glass nimbus-card-shadow-lg border-primary/15">
          <CardHeader className="space-y-4 pb-2">
            <BrandMark large />
            {children}
          </CardHeader>
        </Card>
        <p className="mt-4 text-center text-xs leading-relaxed text-muted-foreground">
          Your files sleep in your own Telegram channels.
          <br />
          Nimbus is just the key.
        </p>
      </div>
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
      <div className="flex h-11 w-11 items-center justify-center rounded-xl bg-primary text-primary-foreground shadow-[0_8px_24px_-8px_oklch(0.72_0.135_222/0.9)]">
        <KeyRound className="h-5 w-5" />
      </div>
      <div>
        <CardTitle className="font-display text-[26px] font-extrabold">Unlock the vault</CardTitle>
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
          {props.busy ? "Unlocking…" : "Enter the vault"}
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
