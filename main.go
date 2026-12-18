/*


Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Package main provides the entry point for the OSP Director Operator.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	_ "k8s.io/client-go/plugin/pkg/client/auth/gcp"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/certwatcher"
	"sigs.k8s.io/controller-runtime/pkg/client/config"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/metrics/filters"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	"go.uber.org/zap/zapcore"

	//cni "github.com/containernetworking/cni/pkg/types"
	networkv1 "github.com/k8snetworkplumbingwg/network-attachment-definition-client/pkg/apis/k8s.cni.cncf.io/v1"
	nmstatev1 "github.com/nmstate/kubernetes-nmstate/api/v1beta1"
	virtv1 "kubevirt.io/api/core/v1"

	sriovnetworkv1 "github.com/k8snetworkplumbingwg/sriov-network-operator/api/v1"
	metal3v1 "github.com/metal3-io/baremetal-operator/apis/metal3.io/v1alpha1"
	machinev1beta1 "github.com/openshift/api/machine/v1beta1"

	"kubevirt.io/client-go/kubecli"
	storageversionmigrations "sigs.k8s.io/kube-storage-version-migrator/pkg/apis/migration/v1alpha1"

	"github.com/openstack-k8s-operators/osp-director-operator/api/shared"
	ospdirectorv1beta1 "github.com/openstack-k8s-operators/osp-director-operator/api/v1beta1"
	ospdirectorv1beta2 "github.com/openstack-k8s-operators/osp-director-operator/api/v1beta2"

	"github.com/openstack-k8s-operators/osp-director-operator/controllers"
	//cdiv1 "kubevirt.io/containerized-data-importer/pkg/apis/core/v1alpha1"
	//templatev1 "github.com/openshift/api/template/v1"
	// +kubebuilder:scaffold:imports
)

const (
	// WebhookPort -
	WebhookPort = 4343
	// WebhookCertDir -
	WebhookCertDir = "/apiserver.local.config/certificates"
	// WebhookCertName -
	WebhookCertName = "apiserver.crt"
	// WebhookKeyName -
	WebhookKeyName = "apiserver.key"
)

var (
	scheme   = runtime.NewScheme()
	setupLog = ctrl.Log.WithName("setup")
)

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(ospdirectorv1beta1.AddToScheme(scheme))
	utilruntime.Must(ospdirectorv1beta2.AddToScheme(scheme))
	//utilruntime.Must(templatev1.AddToScheme(scheme))
	utilruntime.Must(virtv1.AddToScheme(scheme))
	utilruntime.Must(nmstatev1.AddToScheme(scheme))
	utilruntime.Must(networkv1.AddToScheme(scheme))
	//utilruntime.Must(cdiv1.AddToScheme(scheme))
	utilruntime.Must(metal3v1.AddToScheme(scheme))
	utilruntime.Must(machinev1beta1.AddToScheme(scheme))
	utilruntime.Must(sriovnetworkv1.AddToScheme(scheme))
	utilruntime.Must(storageversionmigrations.AddToScheme(scheme))
	// +kubebuilder:scaffold:scheme
}

func main() {
	var metricsAddr string
	var metricsCertPath, metricsCertName, metricsCertKey string
	var webhookCertPath, webhookCertName, webhookCertKey string
	var enableLeaderElection bool
	var enableWebhooks bool
	var probeAddr string
	var pprofAddr string
	var webhookPort int
	var secureMetrics bool
	var enableHTTP2 bool
	var tlsOpts []func(*tls.Config)
	flag.BoolVar(&enableHTTP2, "enable-http2", false, "If HTTP/2 should be enabled for the metrics and webhook servers.")
	flag.StringVar(&metricsAddr, "metrics-bind-address", "0", "The address the metrics endpoint binds to. "+
		"Use :8443 for HTTPS or :8080 for HTTP, or leave as 0 to disable the metrics service.")
	flag.StringVar(&probeAddr, "health-probe-bind-address", ":8081", "The address the probe endpoint binds to.")
	flag.StringVar(&pprofAddr, "pprof-bind-address", "", "The address the pprof endpoint binds to. Set to empty to disable pprof")
	flag.IntVar(&webhookPort, "webhook-bind-address", 4343, "The port the webhook server binds to.")
	flag.BoolVar(&enableLeaderElection, "leader-elect", false,
		"Enable leader election for controller manager. "+
			"Enabling this will ensure there is only one active controller manager.")
	flag.BoolVar(&secureMetrics, "metrics-secure", true,
		"If set, the metrics endpoint is served securely via HTTPS. Use --metrics-secure=false to use HTTP instead.")
	flag.StringVar(&webhookCertPath, "webhook-cert-path", "", "The directory that contains the webhook certificate.")
	flag.StringVar(&webhookCertName, "webhook-cert-name", "tls.crt", "The name of the webhook certificate file.")
	flag.StringVar(&webhookCertKey, "webhook-cert-key", "tls.key", "The name of the webhook key file.")
	flag.StringVar(&metricsCertPath, "metrics-cert-path", "",
		"The directory that contains the metrics server certificate.")
	flag.StringVar(&metricsCertName, "metrics-cert-name", "tls.crt", "The name of the metrics server certificate file.")
	flag.StringVar(&metricsCertKey, "metrics-cert-key", "tls.key", "The name of the metrics server key file.")
	devMode, err := strconv.ParseBool(os.Getenv("DEV_MODE"))
	if err != nil {
		devMode = true
	}

	opts := zap.Options{
		Development: devMode,
		TimeEncoder: zapcore.ISO8601TimeEncoder,
	}
	opts.BindFlags(flag.CommandLine)
	flag.Parse()

	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&opts)))

	namespaces, err := getWatchNamespaces()
	if err != nil {
		setupLog.Error(err, "failed to get WatchNamespace")
		os.Exit(1)
	}

	operatorNamespace, err := getOperatorNamespace(serviceAccountNamespaceFile)
	if err != nil {
		setupLog.Error(err, "failed to determine the operator namespace")
		os.Exit(1)
	}
	if operatorNamespace == "" {
		// Not running in a pod (e.g. "make run"): the manager uses the
		// caller's kubeconfig credentials, not the operator ServiceAccount.
		setupLog.Info("operator namespace not found, skipping WATCH_NAMESPACE namespace check")
	} else if err := validateOperatorNamespace(operatorNamespace, namespaces); err != nil {
		setupLog.Error(err, "invalid WATCH_NAMESPACE")
		os.Exit(1)
	}

	// if the enable-http2 flag is false (the default), http/2 should be disabled
	// due to its vulnerabilities. More specifically, disabling http/2 will
	// prevent from being vulnerable to the HTTP/2 Stream Cancellation and
	// Rapid Reset CVEs. For more information see:
	// - https://github.com/advisories/GHSA-qppj-fm5r-hxr3
	// - https://github.com/advisories/GHSA-4374-p667-p6c8
	disableHTTP2 := func(c *tls.Config) {
		setupLog.Info("disabling http/2")
		c.NextProtos = []string{"http/1.1"}
	}

	if !enableHTTP2 {
		tlsOpts = append(tlsOpts, disableHTTP2)
	}

	// Create watchers for metrics and webhooks certificates
	var metricsCertWatcher, webhookCertWatcher *certwatcher.CertWatcher

	// Initial webhook TLS options
	webhookTLSOpts := tlsOpts

	if len(webhookCertPath) > 0 {
		setupLog.Info("Initializing webhook certificate watcher using provided certificates",
			"webhook-cert-path", webhookCertPath, "webhook-cert-name", webhookCertName, "webhook-cert-key", webhookCertKey)

		webhookCertWatcher, err = certwatcher.New(
			filepath.Join(webhookCertPath, webhookCertName),
			filepath.Join(webhookCertPath, webhookCertKey),
		)
		if err != nil {
			setupLog.Error(err, "failed to initialize webhook certificate watcher")
			os.Exit(1)
		}

		webhookTLSOpts = append(webhookTLSOpts, func(config *tls.Config) {
			config.GetCertificate = webhookCertWatcher.GetCertificate
		})
	}

	webhookServer := webhook.NewServer(webhook.Options{
		Port:     webhookPort,
		CertDir:  WebhookCertDir,
		CertName: WebhookCertName,
		KeyName:  WebhookKeyName,
		TLSOpts:  webhookTLSOpts,
	})

	// Metrics endpoint is enabled in 'config/default/kustomization.yaml'. The Metrics options configure the server.
	// More info:
	// - https://pkg.go.dev/sigs.k8s.io/controller-runtime@v0.21.0/pkg/metrics/server
	// - https://book.kubebuilder.io/reference/metrics.html
	metricsServerOptions := metricsserver.Options{
		BindAddress:   metricsAddr,
		SecureServing: secureMetrics,
		TLSOpts:       tlsOpts,
	}

	if secureMetrics {
		// FilterProvider is used to protect the metrics endpoint with authn/authz.
		// These configurations ensure that only authorized users and service accounts
		// can access the metrics endpoint. The RBAC are configured in 'config/rbac/kustomization.yaml'. More info:
		// https://pkg.go.dev/sigs.k8s.io/controller-runtime@v0.21.0/pkg/metrics/filters#WithAuthenticationAndAuthorization
		metricsServerOptions.FilterProvider = filters.WithAuthenticationAndAuthorization
	}

	// If the certificate is not specified, controller-runtime will automatically
	// generate self-signed certificates for the metrics server. While convenient for development and testing,
	// this setup is not recommended for production.
	if len(metricsCertPath) > 0 {
		setupLog.Info("Initializing metrics certificate watcher using provided certificates",
			"metrics-cert-path", metricsCertPath, "metrics-cert-name", metricsCertName, "metrics-cert-key", metricsCertKey)

		metricsCertWatcher, err = certwatcher.New(
			filepath.Join(metricsCertPath, metricsCertName),
			filepath.Join(metricsCertPath, metricsCertKey),
		)
		if err != nil {
			setupLog.Error(err, "failed to initialize metrics certificate watcher")
			os.Exit(1)
		}

		metricsServerOptions.TLSOpts = append(metricsServerOptions.TLSOpts, func(config *tls.Config) {
			config.GetCertificate = metricsCertWatcher.GetCertificate
		})
	}

	options := ctrl.Options{
		Scheme:                 scheme,
		Metrics:                metricsServerOptions,
		WebhookServer:          webhookServer,
		PprofBindAddress:       pprofAddr,
		HealthProbeBindAddress: probeAddr,
		LeaderElection:         enableLeaderElection,
		LeaderElectionID:       "576d6738.openstack.org",
		// LeaderElectionReleaseOnCancel defines if the leader should step down voluntarily
		// when the Manager ends. This requires the binary to immediately end when the
		// Manager is stopped, otherwise, this setting is unsafe. Setting this significantly
		// speeds up voluntary leader transitions as the new leader don't have to wait
		// LeaseDuration time first.
		//
		// In the default scaffold provided, the program ends immediately after
		// the manager stops, so would be fine to enable this option. However,
		// if you are doing or is intended to do any operation such as perform cleanups
		// after the manager stops then its usage might be unsafe.
		// LeaderElectionReleaseOnCancel: true,
	}

	// Restrict the cache to the watched namespaces. Cluster-wide watching is
	// intentionally not supported: the operator runs with a cluster-scoped
	// ServiceAccount, so reconciling CRs from arbitrary namespaces would let
	// users with namespace-scoped edit rights drive privileged operations.
	defaultNamespaces := make(map[string]cache.Config)
	for _, ns := range namespaces {
		defaultNamespaces[ns] = cache.Config{}
	}
	options.Cache.DefaultNamespaces = defaultNamespaces
	setupLog.Info(fmt.Sprintf("Namespaces added to the cache: %s", strings.Join(namespaces, ",")))

	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), options)
	if err != nil {
		setupLog.Error(err, "unable to start manager")
		os.Exit(1)
	}

	cfg, err := config.GetConfig()
	if err != nil {
		setupLog.Error(err, "")
		os.Exit(1)
	}
	kclient, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		setupLog.Error(err, "")
		os.Exit(1)
	}

	kubevirtClient, err := kubecli.GetKubevirtClientFromRESTConfig(cfg)
	if err != nil {
		setupLog.Error(err, "")
		os.Exit(1)
	}

	checker := healthz.Ping
	if strings.ToLower(os.Getenv("ENABLE_WEBHOOKS")) != "false" {
		enableWebhooks = true
	}

	if err = (&controllers.OpenStackControlPlaneReconciler{
		Client:  mgr.GetClient(),
		Kclient: kclient,
		Log:     ctrl.Log.WithName("controllers").WithName("OpenStackControlPlane"),
		Scheme:  mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "OpenStackControlPlane")
		os.Exit(1)
	}
	if err = (&controllers.OpenStackVMSetReconciler{
		Client:         mgr.GetClient(),
		Kclient:        kclient,
		Log:            ctrl.Log.WithName("controllers").WithName("OpenStackVMSet"),
		Scheme:         mgr.GetScheme(),
		KubevirtClient: kubevirtClient,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "OpenStackVMSet")
		os.Exit(1)
	}
	if err = (&controllers.OpenStackProvisionServerReconciler{
		Client:  mgr.GetClient(),
		Kclient: kclient,
		Log:     ctrl.Log.WithName("controllers").WithName("OpenStackProvisionServer"),
		Scheme:  mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "OpenStackProvisionServer")
		os.Exit(1)
	}
	if err = (&controllers.OpenStackBaremetalSetReconciler{
		Client:  mgr.GetClient(),
		Kclient: kclient,
		Log:     ctrl.Log.WithName("controllers").WithName("OpenStackBaremetalSet"),
		Scheme:  mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "OpenStackBaremetalSet")
		os.Exit(1)
	}
	if err = (&controllers.OpenStackClientReconciler{
		Client:  mgr.GetClient(),
		Kclient: kclient,
		Log:     ctrl.Log.WithName("controllers").WithName("OpenStackClient"),
		Scheme:  mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "OpenStackClient")
		os.Exit(1)
	}
	if err = (&controllers.OpenStackNetReconciler{
		Client:  mgr.GetClient(),
		Kclient: kclient,
		Log:     ctrl.Log.WithName("controllers").WithName("OpenStackNet"),
		Scheme:  mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "OpenStackNet")
		os.Exit(1)
	}
	if err = (&controllers.OpenStackConfigGeneratorReconciler{
		Client:  mgr.GetClient(),
		Kclient: kclient,
		Log:     ctrl.Log.WithName("controllers").WithName("OpenStackConfigGenerator"),
		Scheme:  mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "OpenStackConfigGenerator")
		os.Exit(1)
	}
	if err = (&controllers.OpenStackEphemeralHeatReconciler{
		Client:  mgr.GetClient(),
		Kclient: kclient,
		Log:     ctrl.Log.WithName("controllers").WithName("OpenStackEphemeralHeat"),
		Scheme:  mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "OpenStackEphemeralHeat")
		os.Exit(1)
	}

	if err = (&controllers.OpenStackConfigVersionReconciler{
		Client:  mgr.GetClient(),
		Kclient: kclient,
		Log:     ctrl.Log.WithName("controllers").WithName("OpenStackConfigVersion"),
		Scheme:  mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "OpenStackConfigVersion")
		os.Exit(1)
	}

	if err = (&controllers.OpenStackMACAddressReconciler{
		Client:  mgr.GetClient(),
		Kclient: kclient,
		Log:     ctrl.Log.WithName("controllers").WithName("OpenStackMACAddress"),
		Scheme:  mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "OpenStackMACAddress")
		os.Exit(1)
	}

	if err = (&controllers.OpenStackNetConfigReconciler{
		Client:  mgr.GetClient(),
		Kclient: kclient,
		Log:     ctrl.Log.WithName("controllers").WithName("OpenStackNetConfig"),
		Scheme:  mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "OpenStackNetConfig")
		os.Exit(1)
	}

	if err = (&controllers.OpenStackNetAttachmentReconciler{
		Client:  mgr.GetClient(),
		Kclient: kclient,
		Log:     ctrl.Log.WithName("controllers").WithName("OpenStackNetAttachment"),
		Scheme:  mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "OpenStackNetAttachment")
		os.Exit(1)
	}

	if err = (&controllers.OpenStackBackupReconciler{
		Client:  mgr.GetClient(),
		Kclient: kclient,
		Log:     ctrl.Log.WithName("controllers").WithName("OpenStackBackup"),
		Scheme:  mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "OpenStackBackup")
		os.Exit(1)
	}

	if err = (&controllers.OpenStackBackupRequestReconciler{
		Client:  mgr.GetClient(),
		Kclient: kclient,
		Log:     ctrl.Log.WithName("controllers").WithName("OpenStackBackupRequest"),
		Scheme:  mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "OpenStackBackupRequest")
		os.Exit(1)
	}

	if err = (&controllers.OpenStackDeployReconciler{
		Client:  mgr.GetClient(),
		Kclient: kclient,
		Log:     ctrl.Log.WithName("controllers").WithName("OpenStackDeploy"),
		Scheme:  mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "OpenStackDeploy")
		os.Exit(1)
	}

	if err = (&controllers.OpenStackIPSetReconciler{
		Client:  mgr.GetClient(),
		Kclient: kclient,
		Log:     ctrl.Log.WithName("controllers").WithName("OpenStackIPSet"),
		Scheme:  mgr.GetScheme(),
	}).SetupWithManager(context.Background(), mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "OpenStackIPSet")
		os.Exit(1)
	}

	if enableWebhooks {
		//
		// DEFAULTS
		//
		openstackControlPlaneDefaults := shared.OpenStackControlPlaneDefaults{
			OpenStackRelease: os.Getenv("OPENSTACK_RELEASE_DEFAULT"),
		}

		openstackClientDefaults := ospdirectorv1beta1.OpenStackClientDefaults{
			ImageURL: os.Getenv("OPENSTACKCLIENT_IMAGE_URL_DEFAULT"),
		}

		ephemeralHeatDefaults := ospdirectorv1beta1.OpenStackEphemeralHeatDefaults{
			HeatAPIImageURL:    os.Getenv("HEAT_API_IMAGE_URL_DEFAULT"),
			HeatEngineImageURL: os.Getenv("HEAT_ENGINE_IMAGE_URL_DEFAULT"),
			MariaDBImageURL:    os.Getenv("MARIADB_IMAGE_URL_DEFAULT"),
			RabbitImageURL:     os.Getenv("RABBITMQ_IMAGE_URL_DEFAULT"),
		}

		provisionServerDefaults := ospdirectorv1beta1.OpenStackProvisionServerDefaults{
			DownloaderImageURL: os.Getenv("DOWNLOADER_IMAGE_URL_DEFAULT"),
			AgentImageURL:      os.Getenv("AGENT_IMAGE_URL_DEFAULT"),
			ApacheImageURL:     os.Getenv("APACHE_IMAGE_URL_DEFAULT"),
		}

		openstackDeployDefaults := ospdirectorv1beta1.OpenStackDeployDefaults{
			AgentImageURL: os.Getenv("AGENT_IMAGE_URL_DEFAULT"),
		}

		openstackConfigGeneratorDefaults := ospdirectorv1beta1.OpenStackConfigGeneratorDefaults{
			ImageURL: os.Getenv("OPENSTACKCLIENT_IMAGE_URL_DEFAULT"),
		}

		//
		// Register webhooks
		//
		if err = (&ospdirectorv1beta1.OpenStackBaremetalSet{}).SetupWebhookWithManager(mgr); err != nil {
			setupLog.Error(err, "unable to create webhook", "webhook", "OpenStackBaremetalSet")
			os.Exit(1)
		}

		if err = (&ospdirectorv1beta1.OpenStackEphemeralHeat{}).SetupWebhookWithManager(mgr, ephemeralHeatDefaults); err != nil {
			setupLog.Error(err, "unable to create webhook", "webhook", "OpenStackEphemeralHeat")
			os.Exit(1)
		}

		if err = (&ospdirectorv1beta1.OpenStackProvisionServer{}).SetupWebhookWithManager(mgr, provisionServerDefaults); err != nil {
			setupLog.Error(err, "unable to create webhook", "webhook", "OpenStackProvisionServer")
			os.Exit(1)
		}

		if err = (&ospdirectorv1beta2.OpenStackControlPlane{}).SetupWebhookWithManager(mgr, openstackControlPlaneDefaults); err != nil {
			setupLog.Error(err, "unable to create webhook", "webhook", "OpenStackControlPlane")
			os.Exit(1)
		}

		if err = (&ospdirectorv1beta2.OpenStackVMSet{}).SetupWebhookWithManager(mgr); err != nil {
			setupLog.Error(err, "unable to create webhook", "webhook", "OpenStackVMSet")
			os.Exit(1)
		}

		if err = (&ospdirectorv1beta1.OpenStackConfigGenerator{}).SetupWebhookWithManager(mgr, openstackConfigGeneratorDefaults); err != nil {
			setupLog.Error(err, "unable to create webhook", "webhook", "OpenStackConfigGenerator")
			os.Exit(1)
		}

		if err = (&ospdirectorv1beta1.OpenStackNetConfig{}).SetupWebhookWithManager(mgr); err != nil {
			setupLog.Error(err, "unable to create webhook", "webhook", "OpenStackNetConfig")
			os.Exit(1)
		}

		if err = (&ospdirectorv1beta1.OpenStackNetAttachment{}).SetupWebhookWithManager(mgr); err != nil {
			setupLog.Error(err, "unable to create webhook", "webhook", "OpenStackNetAttachment")
			os.Exit(1)
		}

		if err = (&ospdirectorv1beta1.OpenStackNet{}).SetupWebhookWithManager(mgr); err != nil {
			setupLog.Error(err, "unable to create webhook", "webhook", "OpenStackNet")
			os.Exit(1)
		}
		if err = (&ospdirectorv1beta2.OpenStackBackup{}).SetupWebhookWithManager(mgr); err != nil {
			setupLog.Error(err, "unable to create webhook", "webhook", "OpenStackBackup")
			os.Exit(1)
		}
		if err = (&ospdirectorv1beta1.OpenStackBackupRequest{}).SetupWebhookWithManager(mgr); err != nil {
			setupLog.Error(err, "unable to create webhook", "webhook", "OpenStackBackupRequest")
			os.Exit(1)
		}

		if err = (&ospdirectorv1beta1.OpenStackDeploy{}).SetupWebhookWithManager(mgr, openstackDeployDefaults); err != nil {
			setupLog.Error(err, "unable to create webhook", "webhook", "OpenStackDeploy")
			os.Exit(1)
		}

		if err = (&ospdirectorv1beta1.OpenStackClient{}).SetupWebhookWithManager(mgr, openstackClientDefaults); err != nil {
			setupLog.Error(err, "unable to create webhook", "webhook", "OpenStackClient")
			os.Exit(1)
		}

		if err = (&ospdirectorv1beta1.OpenStackIPSet{}).SetupWebhookWithManager(mgr); err != nil {
			setupLog.Error(err, "unable to create webhook", "webhook", "OpenStackIPSet")
			os.Exit(1)
		}
		checker = mgr.GetWebhookServer().StartedChecker()
	}

	// +kubebuilder:scaffold:builder

	if metricsCertWatcher != nil {
		setupLog.Info("Adding metrics certificate watcher to manager")
		if err := mgr.Add(metricsCertWatcher); err != nil {
			setupLog.Error(err, "unable to add metrics certificate watcher to manager")
			os.Exit(1)
		}
	}

	if webhookCertWatcher != nil {
		setupLog.Info("Adding webhook certificate watcher to manager")
		if err := mgr.Add(webhookCertWatcher); err != nil {
			setupLog.Error(err, "unable to add webhook certificate watcher to manager")
			os.Exit(1)
		}
	}

	if err := mgr.AddHealthzCheck("healthz", checker); err != nil {
		setupLog.Error(err, "unable to set up health check")
		os.Exit(1)
	}
	if err := mgr.AddReadyzCheck("readyz", checker); err != nil {
		setupLog.Error(err, "unable to set up ready check")
		os.Exit(1)
	}

	setupLog.Info("starting manager")
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		setupLog.Error(err, "problem running manager")
		os.Exit(1)
	}
}

// getWatchNamespaces returns the list of namespaces the operator should be
// watching for changes, parsed from the comma separated WATCH_NAMESPACE env var.
// An unset or empty value is rejected: the operator does not support running
// with cluster scope.
func getWatchNamespaces() ([]string, error) {
	// WatchNamespaceEnvVar is the constant for env variable WATCH_NAMESPACE
	// which specifies the Namespace(s) to watch.
	var watchNamespaceEnvVar = "WATCH_NAMESPACE"

	value, found := os.LookupEnv(watchNamespaceEnvVar)
	if !found {
		return nil, fmt.Errorf("%s must be set", watchNamespaceEnvVar)
	}
	return parseWatchNamespaces(value)
}

// parseWatchNamespaces splits a comma separated namespace list, trimming
// whitespace and dropping empty entries. It returns an error if no namespace
// remains, as an empty list would mean watching all namespaces.
func parseWatchNamespaces(value string) ([]string, error) {
	namespaces := []string{}
	seen := map[string]bool{}
	for _, ns := range strings.Split(value, ",") {
		ns = strings.TrimSpace(ns)
		if ns == "" || seen[ns] {
			continue
		}
		seen[ns] = true
		namespaces = append(namespaces, ns)
	}
	if len(namespaces) == 0 {
		return nil, fmt.Errorf("WATCH_NAMESPACE must list at least one namespace; " +
			"watching all namespaces is not supported")
	}
	return namespaces, nil
}

// serviceAccountNamespaceFile holds the namespace of the pod's ServiceAccount,
// i.e. the namespace the operator is installed in.
const serviceAccountNamespaceFile = "/var/run/secrets/kubernetes.io/serviceaccount/namespace"

// getOperatorNamespace returns the namespace the operator runs in, read from
// the ServiceAccount namespace file. It returns an empty string if the file
// does not exist, which is the case when the manager runs outside a pod.
func getOperatorNamespace(path string) (string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

// validateOperatorNamespace makes sure the operator's own namespace is one of
// the watched namespaces. The operator acts with its own ServiceAccount, which
// holds cluster-scoped permissions. Users with edit/admin in a watched
// namespace can drive that ServiceAccount through the CRs, which is only
// acceptable when they could already run pods as it, i.e. when the
// ServiceAccount lives in a watched namespace (OwnNamespace install).
func validateOperatorNamespace(operatorNamespace string, namespaces []string) error {
	for _, ns := range namespaces {
		if ns == operatorNamespace {
			return nil
		}
	}
	return fmt.Errorf("the operator namespace %q must be one of the WATCH_NAMESPACE namespaces %v; "+
		"installing the operator in a namespace it does not watch is not supported",
		operatorNamespace, namespaces)
}
