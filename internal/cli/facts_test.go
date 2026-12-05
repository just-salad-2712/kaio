package cli

import (
	"context"
	"strings"
	"testing"

	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/just-salad-2712/kaio/internal/kube"
)

// 230-AC8: a CSIDriver KAIO did not install for this platform is a foreign
// driver; one labelled by KAIO's own release is not.
func TestGatherFacts(t *testing.T) {
	t.Parallel()
	driver := func(name string, labels map[string]string) *storagev1.CSIDriver {
		return &storagev1.CSIDriver{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels}}
	}
	c := fake.NewClientBuilder().WithObjects(
		driver("ebs.csi.aws.com", map[string]string{"app.kubernetes.io/managed-by": "EKS"}),
		driver("efs.csi.aws.com", map[string]string{"kaio.io/platform": "demo-cluster"}),
		driver("hostpath.csi.k8s.io", map[string]string{"kaio.io/platform": "other-cluster"}),
	).Build()
	f, err := gatherFacts(context.Background(), kube.NewReadClient(c), "demo-cluster")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.ForeignCSIDrivers, " "); got != "ebs.csi.aws.com hostpath.csi.k8s.io" {
		t.Fatalf("ForeignCSIDrivers = %s", got)
	}
}
