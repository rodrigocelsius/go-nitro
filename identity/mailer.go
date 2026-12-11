package identity

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"text/template"
)

// Mail kinds, one template each.
const (
	MailVerifyEmail        = "verify_email"
	MailAccountExists      = "account_exists"
	MailResetPassword      = "reset_password"
	MailPasswordChanged    = "password_changed"
	MailConfirmEmailChange = "confirm_email_change"
	MailEmailChanged       = "email_changed"
	MailAccountDeleted     = "account_deleted"
	MailMFAEnabled         = "mfa_enabled"
	MailMFADisabled        = "mfa_disabled"
	MailRecoveryCodeUsed   = "recovery_code_used"
	MailLoginLink          = "login_link"
	MailIdentityLinked     = "identity_linked"
	MailPasskeyAdded       = "passkey_added"
	MailInvitation         = "invitation"
)

// Message is one transactional e-mail.
type Message struct {
	To      string
	Kind    string // Mail* constant
	Subject string
	Text    string
	// Link is the action link inside Text, when the kind has one.
	Link string
	// Code is the one-time code inside Text (MailLoginLink).
	Code string
	// OrgID is the organization the message is sent on behalf of
	// (MailInvitation), for a mailer that picks a sender per organization.
	OrgID string
}

// Mailer delivers messages. Identity sends after the transaction commits, in
// the background, so delivery time never reveals whether an account exists.
type Mailer interface {
	Send(ctx context.Context, m Message) error
}

// MailerFunc adapts a function to Mailer.
type MailerFunc func(ctx context.Context, m Message) error

func (f MailerFunc) Send(ctx context.Context, m Message) error { return f(ctx, m) }

// LogMailer writes messages to a slog.Logger instead of sending them: the
// development default, so verification and reset links show up in the log.
type LogMailer struct {
	Logger *slog.Logger // nil = slog.Default()
}

func (l LogMailer) Send(_ context.Context, m Message) error {
	lg := l.Logger
	if lg == nil {
		lg = slog.Default()
	}
	lg.Info("identity: mail (not sent: LogMailer)", "to", m.To, "kind", m.Kind, "subject", m.Subject, "link", m.Link, "code", m.Code)
	return nil
}

// mailData feeds the templates.
type mailData struct {
	App      string
	Name     string
	Email    string
	NewEmail string
	Link     string
	Code     string
	Provider string
	Org      string
	Role     string
	OrgID    string
}

type mailTemplate struct {
	subject string
	body    string
}

// mailTemplates[locale][kind]. Override with WithMailTemplate.
var mailTemplates = map[string]map[string]mailTemplate{
	"en": {
		MailVerifyEmail: {
			"Confirm your email address",
			"Hello{{if .Name}} {{.Name}}{{end}},\n\nConfirm your email address for {{.App}}:\n\n{{.Link}}\n\nIf you did not create an account, ignore this message.\n",
		},
		MailAccountExists: {
			"You already have an account",
			"Hello{{if .Name}} {{.Name}}{{end}},\n\nSomeone tried to create a {{.App}} account with this email address, which already has one.\nIf it was you, sign in or reset your password. Otherwise, ignore this message.\n",
		},
		MailResetPassword: {
			"Reset your password",
			"Hello{{if .Name}} {{.Name}}{{end}},\n\nReset your {{.App}} password:\n\n{{.Link}}\n\nIf you did not ask for it, ignore this message; your password stays the same.\n",
		},
		MailPasswordChanged: {
			"Your password was changed",
			"Hello{{if .Name}} {{.Name}}{{end}},\n\nThe password of your {{.App}} account was changed and your other sessions were signed out.\nIf it was not you, reset your password now.\n",
		},
		MailConfirmEmailChange: {
			"Confirm your new email address",
			"Hello{{if .Name}} {{.Name}}{{end}},\n\nConfirm {{.NewEmail}} as the new email address of your {{.App}} account:\n\n{{.Link}}\n",
		},
		MailEmailChanged: {
			"Your email address was changed",
			"Hello{{if .Name}} {{.Name}}{{end}},\n\nThe email address of your {{.App}} account was changed to {{.NewEmail}}.\nIf it was not you, contact support now.\n",
		},
		MailAccountDeleted: {
			"Your account was deleted",
			"Hello{{if .Name}} {{.Name}}{{end}},\n\nYour {{.App}} account and its sessions were deleted.\n",
		},
		MailMFAEnabled: {
			"Two-factor authentication is on",
			"Hello{{if .Name}} {{.Name}}{{end}},\n\nTwo-factor authentication was turned on for your {{.App}} account and your other sessions were signed out.\nIf it was not you, reset your password and contact support now.\n",
		},
		MailMFADisabled: {
			"Two-factor authentication is off",
			"Hello{{if .Name}} {{.Name}}{{end}},\n\nTwo-factor authentication was turned off for your {{.App}} account and your other sessions were signed out.\nIf it was not you, reset your password and contact support now.\n",
		},
		MailRecoveryCodeUsed: {
			"A recovery code was used",
			"Hello{{if .Name}} {{.Name}}{{end}},\n\nA recovery code was used to sign in to your {{.App}} account.\nIf it was not you, reset your password and generate new recovery codes now.\n",
		},
		MailIdentityLinked: {
			"A sign-in method was added",
			"Hello{{if .Name}} {{.Name}}{{end}},\n\nYour {{.App}} account can now be signed in to with {{.Provider}}.\nIf it was not you, remove it from your account and contact support now.\n",
		},
		MailPasskeyAdded: {
			"A passkey was added",
			"Hello{{if .Name}} {{.Name}}{{end}},\n\nA passkey named \"{{.Provider}}\" can now sign in to your {{.App}} account.\nIf it was not you, remove it from your account and contact support now.\n",
		},
		MailInvitation: {
			"You are invited to {{.Org}}",
			"Hello,\n\nYou are invited to join {{.Org}} on {{.App}} as {{.Role}}:\n\n{{.Link}}\n\nSign in or create an account with this email address to accept. If you did not expect it, ignore this message.\n",
		},
		MailLoginLink: {
			"Your sign-in link",
			"Hello{{if .Name}} {{.Name}}{{end}},\n\nSign in to {{.App}}:\n\n{{.Link}}\n\nOr enter this code: {{.Code}}\n\nThe link and the code work once and expire soon. If you did not ask for them, ignore this message.\n",
		},
	},
	"pt-BR": {
		MailVerifyEmail: {
			"Confirme seu e-mail",
			"Olá{{if .Name}}, {{.Name}}{{end}}.\n\nConfirme seu endereço de e-mail no {{.App}}:\n\n{{.Link}}\n\nSe você não criou uma conta, ignore esta mensagem.\n",
		},
		MailAccountExists: {
			"Você já tem uma conta",
			"Olá{{if .Name}}, {{.Name}}{{end}}.\n\nAlguém tentou criar uma conta no {{.App}} com este e-mail, que já tem conta.\nSe foi você, entre ou redefina sua senha. Caso contrário, ignore esta mensagem.\n",
		},
		MailResetPassword: {
			"Redefina sua senha",
			"Olá{{if .Name}}, {{.Name}}{{end}}.\n\nRedefina sua senha do {{.App}}:\n\n{{.Link}}\n\nSe você não pediu, ignore esta mensagem; sua senha continua a mesma.\n",
		},
		MailPasswordChanged: {
			"Sua senha foi alterada",
			"Olá{{if .Name}}, {{.Name}}{{end}}.\n\nA senha da sua conta no {{.App}} foi alterada e suas outras sessões foram encerradas.\nSe não foi você, redefina sua senha agora.\n",
		},
		MailConfirmEmailChange: {
			"Confirme seu novo e-mail",
			"Olá{{if .Name}}, {{.Name}}{{end}}.\n\nConfirme {{.NewEmail}} como o novo e-mail da sua conta no {{.App}}:\n\n{{.Link}}\n",
		},
		MailEmailChanged: {
			"Seu e-mail foi alterado",
			"Olá{{if .Name}}, {{.Name}}{{end}}.\n\nO e-mail da sua conta no {{.App}} foi alterado para {{.NewEmail}}.\nSe não foi você, fale com o suporte agora.\n",
		},
		MailAccountDeleted: {
			"Sua conta foi excluída",
			"Olá{{if .Name}}, {{.Name}}{{end}}.\n\nSua conta no {{.App}} e as sessões dela foram excluídas.\n",
		},
		MailMFAEnabled: {
			"Verificação em duas etapas ativada",
			"Olá{{if .Name}}, {{.Name}}{{end}}.\n\nA verificação em duas etapas foi ativada na sua conta no {{.App}} e as suas outras sessões foram encerradas.\nSe não foi você, redefina sua senha e fale com o suporte agora.\n",
		},
		MailMFADisabled: {
			"Verificação em duas etapas desativada",
			"Olá{{if .Name}}, {{.Name}}{{end}}.\n\nA verificação em duas etapas foi desativada na sua conta no {{.App}} e as suas outras sessões foram encerradas.\nSe não foi você, redefina sua senha e fale com o suporte agora.\n",
		},
		MailRecoveryCodeUsed: {
			"Um código de recuperação foi usado",
			"Olá{{if .Name}}, {{.Name}}{{end}}.\n\nUm código de recuperação foi usado para entrar na sua conta no {{.App}}.\nSe não foi você, redefina sua senha e gere novos códigos de recuperação agora.\n",
		},
		MailIdentityLinked: {
			"Uma forma de acesso foi adicionada",
			"Olá{{if .Name}}, {{.Name}}{{end}}.\n\nSua conta no {{.App}} agora pode ser acessada com {{.Provider}}.\nSe não foi você, remova esse acesso da sua conta e fale com o suporte agora.\n",
		},
		MailPasskeyAdded: {
			"Uma passkey foi adicionada",
			"Olá{{if .Name}}, {{.Name}}{{end}}.\n\nUma passkey chamada \"{{.Provider}}\" agora pode entrar na sua conta no {{.App}}.\nSe não foi você, remova-a da sua conta e fale com o suporte agora.\n",
		},
		MailInvitation: {
			"Você foi convidado para {{.Org}}",
			"Olá.\n\nVocê foi convidado para entrar em {{.Org}} no {{.App}} como {{.Role}}:\n\n{{.Link}}\n\nEntre ou crie uma conta com este endereço de e-mail para aceitar. Se não esperava por isso, ignore esta mensagem.\n",
		},
		MailLoginLink: {
			"Seu link de acesso",
			"Olá{{if .Name}}, {{.Name}}{{end}}.\n\nEntre no {{.App}}:\n\n{{.Link}}\n\nOu digite este código: {{.Code}}\n\nO link e o código valem uma vez e expiram em pouco tempo. Se você não pediu, ignore esta mensagem.\n",
		},
	},
}

// renderMail builds the message of kind in locale (falling back to "en").
func renderMail(templates map[string]map[string]mailTemplate, locale, kind string, d mailData) (Message, error) {
	set, ok := templates[locale]
	if !ok {
		// "pt-PT" → "pt" → any "pt-…"; else English.
		lang := locale
		if i := strings.IndexByte(locale, '-'); i > 0 {
			lang = locale[:i]
		}
		if set, ok = templates[lang]; !ok {
			for k, v := range templates {
				if strings.HasPrefix(k, lang+"-") {
					set, ok = v, true
					break
				}
			}
		}
		if !ok {
			set = templates["en"]
		}
	}
	tpl, ok := set[kind]
	if !ok {
		tpl, ok = templates["en"][kind]
		if !ok {
			return Message{}, fmt.Errorf("identity: no mail template %q", kind)
		}
	}
	render := func(name, src string) (string, error) {
		t, err := template.New(name).Option("missingkey=error").Parse(src)
		if err != nil {
			return "", err
		}
		var buf bytes.Buffer
		if err := t.Execute(&buf, d); err != nil {
			return "", err
		}
		return buf.String(), nil
	}
	subject, err := render(kind+".subject", tpl.subject)
	if err != nil {
		return Message{}, err
	}
	body, err := render(kind+".body", tpl.body)
	if err != nil {
		return Message{}, err
	}
	return Message{To: d.Email, Kind: kind, Subject: subject, Text: body, Link: d.Link, Code: d.Code, OrgID: d.OrgID}, nil
}
