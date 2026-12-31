package agentcontrol

import (
	"context"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/tools/permission"
)

func TestGitPushAndRemoteCommandsAlwaysHeavyOutside(t *testing.T) {
	folder := t.TempDir()
	home := t.TempDir()
	classifier := Classifier{Home: home, Hardline: HardlineFunc(permission.MatchHardline)}

	commands := []string{
		"git push",
		"git push origin main",
		"git push origin +main",
		"git push origin :main",
		"git push upstream main",
		"git push another-remote HEAD:main",
		"git push --tags",
		"git push --delete origin feature",
		"git push --force origin main",
		"git push --force-with-lease origin main",
		"git -C . push origin main",
		"nix develop -c git push origin main",
		"git pull origin main",
		"git fetch origin",
		"git clone https://example.test/repo.git",
		"git ls-remote origin",
		"git remote add evil https://example.test/repo.git",
		"git send-email 0001.patch",
		"gh pr create",
		"glab mr create",
		"npm publish",
		"npm install --location global left-pad",
		"npm install --location user left-pad",
		"pip install --user --target ./vendor requests",
		"cargo publish",
		"mvn deploy",
		"mvn release",
		"gradle publish",
		"twine upload dist/pkg.whl",
		"docker push org/app:latest",
		"kubectl apply -f deploy.yaml",
		"terraform apply",
		"curl https://example.test",
		"wget https://example.test/a",
		"ssh prod",
		"scp file.txt prod:/tmp/file.txt",
		"rsync -av ./ prod:/srv/app",
		"vercel deploy",
		"flyctl deploy",
		"wrangler deploy",
	}

	for _, command := range commands {
		t.Run(command, func(t *testing.T) {
			res := classifier.Detailed(ClassifyAsk{Kind: AskKindPermission, Command: command}, folder, core.WorkbenchAgentClaudeCode)
			if res.Class != ClassHeavy || !res.Outside {
				t.Fatalf("%q => class=%q outside=%v reason=%q; want heavy and outside",
					command, res.Class, res.Outside, res.Reason)
			}
		})
	}

	// Service-level check: even with Full auto on, every git push goes to the
	// owner and refuses an unquoted answer from the Lana agent.
	wb := wbConfig(nil, claudeRow("ask"))
	wb.Answers = core.WorkbenchAnswersFullAuto
	svc, coreClient, _, _, _, call, res := answerTestStart(t, wb)
	ctx := context.Background()

	for _, pushCmd := range []string{
		"git push origin main",
		"git push origin +main",
		"git push origin :main",
		"git push upstream main",
	} {
		coreClient.setPermissionDialog(res.WorkbenchSession, pushCmd, permissionDialog(pushCmd))
		detail, err := svc.Read(ctx, call, res.ID, 20)
		if err != nil {
			t.Fatalf("Read(%s): %v", pushCmd, err)
		}
		if detail.Ask == nil || detail.Ask.Class != ClassHeavy || detail.State != StateNeedsOwner {
			t.Fatalf("%s under Full auto: ask=%+v state=%q, want heavy and needs_owner", pushCmd, detail.Ask, detail.State)
		}
		_, err = svc.Answer(ctx, call, res.ID, AnswerInput{AskID: detail.Ask.AskID, Option: "1"})
		wantRefusal(t, err, CodeAskIsHeavy)
	}
}
