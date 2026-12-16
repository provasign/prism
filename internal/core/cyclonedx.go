package core

// CycloneDX 1.6 JSON, the parts Prism's SBOM and CBOM write. Field order
// follows the specification's; empty fields are omitted, and nothing
// varies between runs on one index (no timestamp, no random serial number),
// so two BOMs of one commit compare byte for byte.

const cdxSpecVersion = "1.6"

type CDXBOM struct {
	BOMFormat    string           `json:"bomFormat"`
	SpecVersion  string           `json:"specVersion"`
	Version      int              `json:"version"`
	Metadata     CDXMetadata      `json:"metadata"`
	Components   []CDXComponent   `json:"components"`
	Dependencies []CDXDependency  `json:"dependencies,omitempty"`
	Compositions []CDXComposition `json:"compositions,omitempty"`
	// Vulnerabilities: absent when not looked up; an empty list says the
	// lookup found none.
	Vulnerabilities *[]CDXVulnerability `json:"vulnerabilities,omitempty"`
}

// CDXLifecycle is the stage of the software's life the BOM describes.
type CDXLifecycle struct {
	Phase string `json:"phase"`
}

type CDXVulnerability struct {
	ID             string             `json:"id"`
	Source         *CDXVulnSource     `json:"source,omitempty"`
	References     []CDXVulnReference `json:"references,omitempty"`
	Ratings        []CDXVulnRating    `json:"ratings,omitempty"`
	Description    string             `json:"description,omitempty"`
	Recommendation string             `json:"recommendation,omitempty"`
	Published      string             `json:"published,omitempty"`
	Updated        string             `json:"updated,omitempty"`
	Affects        []CDXVulnAffects   `json:"affects,omitempty"`
}

type CDXVulnSource struct {
	Name string `json:"name,omitempty"`
	URL  string `json:"url,omitempty"`
}

type CDXVulnReference struct {
	ID     string        `json:"id"`
	Source CDXVulnSource `json:"source"`
}

type CDXVulnRating struct {
	Source   *CDXVulnSource `json:"source,omitempty"`
	Severity string         `json:"severity,omitempty"`
	Method   string         `json:"method,omitempty"`
	Vector   string         `json:"vector,omitempty"`
}

type CDXVulnAffects struct {
	Ref string `json:"ref"`
}

type CDXMetadata struct {
	// Lifecycles: an SBOM is made before the build, from the source tree
	// (CISA's "source" SBOM): "pre-build".
	Lifecycles []CDXLifecycle `json:"lifecycles,omitempty"`
	Tools      *CDXTools      `json:"tools,omitempty"`
	Component  *CDXComponent  `json:"component,omitempty"`
	Properties []CDXProperty  `json:"properties,omitempty"`
}

type CDXTools struct {
	Components []CDXComponent `json:"components"`
}

type CDXComponent struct {
	Type             string               `json:"type"`
	BOMRef           string               `json:"bom-ref,omitempty"`
	Group            string               `json:"group,omitempty"`
	Name             string               `json:"name"`
	Version          string               `json:"version,omitempty"`
	Scope            string               `json:"scope,omitempty"`
	Licenses         []CDXLicenseChoice   `json:"licenses,omitempty"`
	PURL             string               `json:"purl,omitempty"`
	CryptoProperties *CDXCryptoProperties `json:"cryptoProperties,omitempty"`
	Evidence         *CDXEvidence         `json:"evidence,omitempty"`
	Properties       []CDXProperty        `json:"properties,omitempty"`
}

// CDXLicenseChoice is one of a license (an SPDX id, or a name) or an SPDX
// expression.
type CDXLicenseChoice struct {
	License    *CDXLicense `json:"license,omitempty"`
	Expression string      `json:"expression,omitempty"`
}

type CDXLicense struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
}

type CDXProperty struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type CDXEvidence struct {
	Occurrences []CDXOccurrence `json:"occurrences,omitempty"`
}

type CDXOccurrence struct {
	Location          string `json:"location"`
	Line              int    `json:"line,omitempty"`
	Offset            int    `json:"offset,omitempty"`
	Symbol            string `json:"symbol,omitempty"`
	AdditionalContext string `json:"additionalContext,omitempty"`
}

type CDXCryptoProperties struct {
	AssetType                       string                  `json:"assetType"`
	AlgorithmProperties             *CDXAlgorithmProperties `json:"algorithmProperties,omitempty"`
	CertificateProperties           *CDXCertificateProps    `json:"certificateProperties,omitempty"`
	RelatedCryptoMaterialProperties *CDXMaterialProps       `json:"relatedCryptoMaterialProperties,omitempty"`
	ProtocolProperties              *CDXProtocolProps       `json:"protocolProperties,omitempty"`
}

type CDXAlgorithmProperties struct {
	Primitive              string   `json:"primitive,omitempty"`
	ParameterSetIdentifier string   `json:"parameterSetIdentifier,omitempty"`
	Curve                  string   `json:"curve,omitempty"`
	Mode                   string   `json:"mode,omitempty"`
	Padding                string   `json:"padding,omitempty"`
	CryptoFunctions        []string `json:"cryptoFunctions,omitempty"`
	// NistQuantumSecurityLevel: 0 for a quantum-vulnerable algorithm, the
	// FIPS category for a post-quantum parameter set (CryptoQuantum).
	NistQuantumSecurityLevel *int `json:"nistQuantumSecurityLevel,omitempty"`
}

type CDXCertificateProps struct {
	SubjectName           string `json:"subjectName,omitempty"`
	IssuerName            string `json:"issuerName,omitempty"`
	NotValidBefore        string `json:"notValidBefore,omitempty"`
	NotValidAfter         string `json:"notValidAfter,omitempty"`
	SignatureAlgorithmRef string `json:"signatureAlgorithmRef,omitempty"`
	CertificateFormat     string `json:"certificateFormat,omitempty"`
	CertificateExtension  string `json:"certificateExtension,omitempty"`
}

type CDXMaterialProps struct {
	Type         string `json:"type"`
	AlgorithmRef string `json:"algorithmRef,omitempty"`
	Size         int    `json:"size,omitempty"`
	Format       string `json:"format,omitempty"`
}

type CDXProtocolProps struct {
	Type         string           `json:"type"`
	Version      string           `json:"version,omitempty"`
	CipherSuites []CDXCipherSuite `json:"cipherSuites,omitempty"`
}

// CDXCipherSuite is a TLS cipher suite: its name, the bom-refs of its
// algorithms and its code point ("0xC0,0x2F").
type CDXCipherSuite struct {
	Name        string   `json:"name,omitempty"`
	Algorithms  []string `json:"algorithms,omitempty"`
	Identifiers []string `json:"identifiers,omitempty"`
}

type CDXDependency struct {
	Ref       string   `json:"ref"`
	DependsOn []string `json:"dependsOn,omitempty"`
	// Provides: the cryptographic assets a component provides (CBOM).
	Provides []string `json:"provides,omitempty"`
}

// CDXComposition states how complete a relationship is: aggregate is one
// of complete, incomplete, incomplete_first_party_only, unknown, ...
type CDXComposition struct {
	Aggregate    string   `json:"aggregate"`
	Assemblies   []string `json:"assemblies,omitempty"`
	Dependencies []string `json:"dependencies,omitempty"`
}

func newCDXBOM(name, toolVersion string) CDXBOM {
	return CDXBOM{
		BOMFormat:   "CycloneDX",
		SpecVersion: cdxSpecVersion,
		Version:     1,
		Metadata: CDXMetadata{
			Tools: &CDXTools{Components: []CDXComponent{{Type: "application", Group: "provasign", Name: "prism",
				Version: toolVersion}}},
			Component: &CDXComponent{Type: "application", BOMRef: cdxRootRef, Name: name},
		},
		Components: []CDXComponent{},
	}
}

// cdxRootRef is the analysed repository's bom-ref.
const cdxRootRef = "repository"
