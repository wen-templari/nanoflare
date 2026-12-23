package objects

import "testing"

func TestObjectKeyScopesPathToApp(t *testing.T) {
	key, err := objectKey("hello", "avatars/user.png")
	if err != nil {
		t.Fatal(err)
	}
	if key != "apps/hello/avatars/user.png" {
		t.Fatalf("key = %q", key)
	}
}

func TestObjectKeyRejectsEmptyPath(t *testing.T) {
	if _, err := objectKey("hello", ""); err == nil {
		t.Fatal("expected empty object path to fail")
	}
}

func TestDeploymentInventoryScopesKeys(t *testing.T) {
	for _, key := range []string{
		"apps/object-storage-buckets/buckets/b/deployments/d/bundle.json",
		"apps/object-storage-buckets/deployments/d/bundle.json",
		"apps/w/deployments/d/assets/../bundle.json",
		"apps/w/deployments/d/assets//a",
		"apps/w/deployments/d/upload.json",
		"apps/w/deployments//bundle.json",
		"apps/w/staging/d/assets/a",
	} {
		if _, ok := deploymentInventoryKey(key); ok {
			t.Errorf("unexpected cleanup key %q", key)
		}
	}
	for _, relative := range []string{"deployments/d/bundle.json", "deployments/d/assets/css/site.css"} {
		item, ok := deploymentInventoryKey("apps/cf-env-w/" + relative)
		if !ok || item.Worker != "cf-env-w" || item.Deployment != "d" || item.Key != relative {
			t.Fatalf("%+v %t", item, ok)
		}
	}
}
