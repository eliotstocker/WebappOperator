package controller

import (
	"context"
	"fmt"

	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	webappv1alpha1 "github.com/eliotstocker/webapp-operator/api/v1alpha1"
)

func (r *WebsiteReconciler) reconcileIngress(ctx context.Context, website *webappv1alpha1.Website) error {
	ingressName := fmt.Sprintf("%s-ingress", website.Name)
	desired := r.desiredIngress(website, ingressName)

	var existing networkingv1.Ingress
	err := r.Get(ctx, client.ObjectKey{Namespace: website.Namespace, Name: ingressName}, &existing)
	if errors.IsNotFound(err) {
		return r.Create(ctx, desired)
	} else if err != nil {
		return err
	}

	existing.Spec = desired.Spec
	existing.Annotations = desired.Annotations
	return r.Update(ctx, &existing)
}

func (r *WebsiteReconciler) desiredIngress(website *webappv1alpha1.Website, ingressName string) *networkingv1.Ingress {
	pathType := networkingv1.PathTypePrefix
	servicePort := r.ServicePort
	if servicePort == 0 {
		servicePort = 80
	}
	serviceName := r.ServiceName
	if serviceName == "" {
		serviceName = "webapp-operator"
	}

	rules := make([]networkingv1.IngressRule, 0, len(website.Spec.Hostnames))
	for _, host := range website.Spec.Hostnames {
		rules = append(rules, networkingv1.IngressRule{
			Host: host,
			IngressRuleValue: networkingv1.IngressRuleValue{
				HTTP: &networkingv1.HTTPIngressRuleValue{
					Paths: []networkingv1.HTTPIngressPath{
						{
							Path:     "/",
							PathType: &pathType,
							Backend: networkingv1.IngressBackend{
								Service: &networkingv1.IngressServiceBackend{
									Name: serviceName,
									Port: networkingv1.ServiceBackendPort{
										Number: servicePort,
									},
								},
							},
						},
					},
				},
			},
		})
	}

	return &networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{
			Name:        ingressName,
			Namespace:   website.Namespace,
			Annotations: website.Spec.Ingress.Annotations,
			OwnerReferences: []metav1.OwnerReference{
				*metav1.NewControllerRef(website, webappv1alpha1.GroupVersion.WithKind("Website")),
			},
		},
		Spec: networkingv1.IngressSpec{
			IngressClassName: website.Spec.Ingress.ClassName,
			TLS:              website.Spec.Ingress.TLS,
			Rules:            rules,
		},
	}
}
