package sandbox

import "os"

func testEnv(k string) string { return os.Getenv(k) }
