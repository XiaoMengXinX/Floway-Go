package platform

var env = capability[func(name string) (value string, ok bool)]{missing: "Env not initialized — call initEnv() first"}

// InitEnv registers the source of environment variables, such as
// [os.LookupEnv].
func InitEnv(lookup func(name string) (value string, ok bool)) { env.init(lookup) }

// EnvOr returns an environment variable, or defaultValue if it is not set. A
// variable that is set to nothing counts as set.
func EnvOr(name, defaultValue string) string {
	if value, ok := env.get()(name); ok {
		return value
	}
	return defaultValue
}

// RuntimeKind names the kind of deployment.
type RuntimeKind string

const RuntimeNode RuntimeKind = "node"

var runtimeKind = capability[RuntimeKind]{missing: "Runtime kind not initialized — call initRuntimeKind() first"}

func InitRuntimeKind(kind RuntimeKind) { runtimeKind.init(kind) }

func GetRuntimeKind() RuntimeKind { return runtimeKind.get() }
