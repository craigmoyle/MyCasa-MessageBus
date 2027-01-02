package route

import (
	"crypto/ecdsa"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/IceWhaleTech/CasaOS-Common/external"
	"github.com/IceWhaleTech/CasaOS-Common/utils/jwt"
	"github.com/IceWhaleTech/CasaOS-MessageBus/codegen"
	"github.com/IceWhaleTech/CasaOS-MessageBus/config"
	"github.com/IceWhaleTech/CasaOS-MessageBus/service"
	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	echojwt "github.com/labstack/echo-jwt/v4"
	"github.com/labstack/echo/v4"
	echo_middleware "github.com/labstack/echo/v4/middleware"
	middleware "github.com/oapi-codegen/echo-middleware"
)

// same as echo's default format, but logs ${path} instead of ${uri} so `?token=` never reaches the logs.
const logFormat = `{"time":"${time_rfc3339_nano}","id":"${id}","remote_ip":"${remote_ip}","host":"${host}",` +
	`"method":"${method}","path":"${path}","user_agent":"${user_agent}","status":${status},"error":"${error}",` +
	`"latency":${latency},"latency_human":"${latency_human}","bytes_in":${bytes_in},"bytes_out":${bytes_out}}` + "\n"

// seams for tests
var (
	getPublicKey = func() (*ecdsa.PublicKey, error) { return external.GetPublicKey(config.CommonInfo.RuntimePath) }
	logOutput    io.Writer // nil means stdout
)

func NewAPIRouter(swagger *openapi3.T, services *service.Services) (http.Handler, error) {
	apiRoute := NewAPIRoute(services)

	apiPath, err := getAPIPath(getSwaggerURL(swagger))
	if err != nil {
		return nil, err
	}

	e := echo.New()

	// the gateway proxies from 127.0.0.1 with a sanitized X-Forwarded-For; only a loopback hop is trusted,
	// so the loopback exemption below cannot be spoofed with a forged X-Forwarded-For.
	e.IPExtractor = echo.ExtractIPFromXFFHeader(echo.TrustLinkLocal(false), echo.TrustPrivateNet(false))

	e.Use((echo_middleware.CORSWithConfig(echo_middleware.CORSConfig{
		AllowOrigins:     []string{"*"},
		AllowMethods:     []string{echo.POST, echo.GET, echo.OPTIONS, echo.PUT, echo.DELETE},
		AllowHeaders:     []string{echo.HeaderAuthorization, echo.HeaderContentLength, echo.HeaderXCSRFToken, echo.HeaderContentType, echo.HeaderAccessControlAllowOrigin, echo.HeaderAccessControlAllowHeaders, echo.HeaderAccessControlAllowMethods, echo.HeaderConnection, echo.HeaderOrigin, echo.HeaderXRequestedWith},
		ExposeHeaders:    []string{echo.HeaderContentLength, echo.HeaderAccessControlAllowOrigin, echo.HeaderAccessControlAllowHeaders},
		MaxAge:           172800,
		AllowCredentials: true,
	})))

	e.Use(echo_middleware.Gzip())

	e.Use(echo_middleware.LoggerWithConfig(echo_middleware.LoggerConfig{Format: logFormat, Output: logOutput}))

	e.Use(echojwt.WithConfig(echojwt.Config{
		Skipper: func(c echo.Context) bool {
			// internal services (e.g. UserService's event listener) connect from loopback without a token
			return c.RealIP() == "::1" || c.RealIP() == "127.0.0.1"
		},
		ParseTokenFunc: func(c echo.Context, token string) (interface{}, error) {
			valid, claims, err := jwt.Validate(token, getPublicKey)
			// only access tokens: a refresh token is signed with the same key, only the issuer differs
			if err != nil || !valid || claims.Issuer != "casaos" {
				return nil, echo.ErrUnauthorized
			}

			// WebSocket routes also refuse tokens without an expiry.
			if isStreamRoute(c, apiPath) && (claims.ExpiresAt == nil || !claims.ExpiresAt.After(time.Now())) {
				return nil, echo.ErrUnauthorized
			}

			c.Request().Header.Set("user_id", strconv.Itoa(claims.ID))

			return claims, nil
		},
		TokenLookupFuncs: []echo_middleware.ValuesExtractor{
			func(c echo.Context) ([]string, error) {
				token := c.Request().Header.Get(echo.HeaderAuthorization)
				// browsers cannot set headers on a WebSocket, so only these routes also accept `?token=`
				if token == "" && isStreamRoute(c, apiPath) {
					token = c.QueryParam("token")
				}
				return []string{token}, nil
			},
		},
	}))

	e.Use(middleware.OapiRequestValidatorWithOptions(swagger, &middleware.Options{
		Options:               openapi3filter.Options{AuthenticationFunc: openapi3filter.NoopAuthenticationFunc},
		DiscardValidatedValue: true, // handlers read the body exactly as sent
		SilenceServersWarning: true, // the server URL is a relative path, so no Host validation
		// unknown paths and methods answer 400, as they always have
		ErrorHandler: func(_ echo.Context, err *echo.HTTPError) error {
			switch err.Code {
			case http.StatusNotFound:
				err.Code = http.StatusBadRequest
			case http.StatusMethodNotAllowed:
				return echo.NewHTTPError(http.StatusBadRequest, "method not allowed")
			}
			return err
		},
	}))

	codegen.RegisterHandlersWithBaseURL(e, apiRoute, apiPath)

	return e, nil
}

// isStreamRoute is true for the WebSocket (event/action/stream) routes.
func isStreamRoute(c echo.Context, apiPath string) bool {
	switch c.Path() {
	case apiPath + "/event/:source_id", apiPath + "/action/:source_id", apiPath + "/stream":
		return c.Request().Method == echo.GET
	}
	return false
}

func NewDocRouter(swagger *openapi3.T, docHTML string, docYAML string) (http.Handler, error) {
	apiPath, err := getAPIPath(getSwaggerURL(swagger))
	if err != nil {
		return nil, err
	}

	docPath := "/doc" + apiPath

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == docPath {
			if _, err := w.Write([]byte(docHTML)); err != nil {
				w.WriteHeader(http.StatusInternalServerError)
			}
			return
		}

		if r.URL.Path == docPath+"/openapi.yaml" {
			if _, err := w.Write([]byte(docYAML)); err != nil {
				w.WriteHeader(http.StatusInternalServerError)
			}
		}
	}), nil
}

func getSwaggerURL(swagger *openapi3.T) string {
	return swagger.Servers[0].URL
}

func getAPIPath(swaggerURL string) (string, error) {
	u, err := url.Parse(swaggerURL)
	if err != nil {
		return "", err
	}

	return strings.TrimRight(u.Path, "/"), nil
}
