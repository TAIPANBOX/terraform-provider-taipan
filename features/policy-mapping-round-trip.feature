# Written from what this provider promises a Registry user, and from the two
# invariants that govern the mapping layer.
#
# CLAUDE.md is blunt about the limit of anything in this file: "A green
# unit-test run means very little in a Terraform provider. Unit tests here
# check schema shape and mapping; they cannot see a perpetual diff, a missing
# RequiresReplace, or an import that does not round-trip. Only the acceptance
# tests can."
#
# So these scenarios claim exactly one thing: that the conversion between
# Terraform state and the wire is faithful in both directions. They do not
# claim any resource works. The acceptance suite claims that, and nothing here
# substitutes for it.
#
# Why the mapping is worth its own scenarios anyway: invariant 2 says "State
# reflects the backend, it never invents", and this is the layer where an
# invention would be introduced. It is also the layer where a mistake is
# silent. A policy that reaches Wardryx saying something other than what the
# operator wrote does not error; it just governs the wrong thing.

Feature: Turning a policy into the wire and back
  As an operator writing a Wardryx policy in Terraform
  I want what reaches Wardryx to be what I wrote, and what comes back to be what it stored
  So that a rule never quietly governs something other than what I declared

  @test:TestModelToDocumentCarriesEveryFieldTheOperatorWrote
  Scenario: Every field an operator set reaches the wire document
    Given a policy with a target, two denied tools, an allowed domain and every threshold set
    When it is converted for the API
    Then every one of those values appears in the document
    # A dropped field here is not an error, it is a weaker policy. A missing
    # deny_tool is a tool that is now allowed, and nothing says so.

  @test:TestModelToDocumentDoesNotInventListsTheOperatorLeftOut
  Scenario: Lists the operator did not write
    Given a policy whose deny_tool and allow_domains are null or not yet known
    When it is converted for the API
    Then the document carries no entries for them
    # Null and unknown are different states in Terraform and both mean "not
    # something the operator asked for". Reading either as a value is how
    # invariant 2's "never invents" gets broken at its cheapest point.

  @test:TestRecordToModelResolvesEveryOptionalToAConcreteValue
  Scenario: Wardryx returns a policy with its optional fields omitted
    Given a stored policy where every omitempty field was left off the wire
    When it is read back into Terraform state
    Then every attribute with a Default holds a concrete value rather than null
    And a threshold or signal rule wardryx does not hold stays null
    # This is not tidiness. Each of those attributes is Computed with a
    # Default, so planning has already resolved an unset one to its zero
    # value. State holding null instead would disagree with the resolved plan,
    # and that disagreement is a perpetual diff: the exact bug CLAUDE.md says
    # unit tests cannot see. This test does not see it either. It holds the one
    # precondition that makes it impossible from THIS side.

  @test:TestStringListOrEmptyReturnsAnEmptyListNeverNull
  Scenario: A list attribute with nothing in it
    Given a policy field that came back with no entries
    When it becomes a Terraform list
    Then it is an empty list and not a null one

  @test:TestStringOrNullKeepsAnAbsentServerFieldOutOfState
  Scenario: The server did not send an optional string at all
    Given a passport field the API returned as an empty string
    When it becomes Terraform state
    Then state holds null rather than an empty string
    # The opposite rule to the one above, and deliberately so. This attribute
    # is Optional without a Default, so an empty string in state is a value
    # nobody set, and the next plan after an import shows a diff for a field
    # nobody changed.

  @test:TestResolveConfigValuePrefersConfigOverEnvironment
  Scenario: The same setting is given twice
    Given an environment variable and an explicit value in the Terraform config
    When the provider resolves the setting
    Then the config wins
    And an empty, null or not-yet-known config value falls back to the environment
    # Precedence nobody tested. Getting it backwards points a whole
    # configuration at the wrong backend, and it does it quietly, because both
    # values are legitimate.

  @test:TestAPIErrorNamesTheStatusAndTheServerMessage
  Scenario: The backend refuses a write
    Given the API answered with a status code and a message
    When the provider turns that into an error an operator reads
    Then it carries both
    # See the note in the test about what this does NOT hold: invariant 3's
    # error-text half is unchecked in this repository, and this error passes
    # the server's body through verbatim by design.

  @test:TestAnOversizedBackendResponseIsRefusedNotTruncated
  Scenario: The backend answers with an unbounded body
    Given a TokenFuse Cloud or Wardryx response over 1 MiB
    When the provider reads it
    Then the call fails and names the byte cap
    And nothing is decoded as if the body had ended there
    # A truncated body is the dangerous outcome, not the error. Decoding it
    # anyway either fails opaquely deep in the JSON decoder or, worse,
    # succeeds with entries silently missing: invariant 2's "state never
    # invents" broken at the transport layer instead of the mapping layer.
    # This is also the layer a compromised proxy or a misbehaving backend
    # would use to run a `terraform apply` host out of memory.

  @test:TestAnExplicitZeroThresholdReachesWardryx
  Scenario: A threshold of zero
    Given a policy with require_human_above_usd and deny_above_usd set to 0
    When it is written
    Then Wardryx receives both zeros
    # Zero there means "hold" or "deny" every priced call, and absent means no
    # threshold, so dropping it turns the strictest rule into none.

  @test:TestAnAbsentThresholdIsNotReadAsZero
  Scenario: A policy with no threshold
    Given a stored policy with neither threshold
    When it is read back
    Then both are unset in state, not 0

  @test:TestWardryxPolicySchemaMatchesThePinnedFields
  Scenario: Every field Wardryx's PUT accepts has an attribute
    Given the pinned list of Wardryx's policy fields
    Then the resource's attributes are that list, less the three Wardryx refuses at PUT
    # The list itself is held to Wardryx's source by
    # scripts/wardryx-policy-fields.sh in the acceptance job.

  @test:TestAFieldTheProviderDoesNotKnowIsReportedOnRead
  Scenario: Wardryx holds a field this provider version does not know
    Given a stored policy with a newer field
    When Terraform refreshes it
    Then the plan carries a warning that names the field

  @test:TestAWriteThatWouldEraseAnUnknownFieldIsRefused
  Scenario: A write over a field this provider does not know
    Given a stored policy with a newer field
    When the operator applies a change to it
    Then the apply fails naming the field
    And nothing is written

  @test:TestCreateDoesNotEraseAPolicyThatAlreadyExists
  Scenario: Creating a resource for a policy that already exists
    Given a stored policy holding rules the configuration does not mention
    When the operator applies it as a new resource
    Then the apply fails, names the fields and says to import
    And nothing is written

  @test:TestCreateDoesNotChangeAStoredRuleUnseen
  Scenario: Creating over a policy that differs in one value
    Given a stored policy with deny_above_usd 0
    When the operator creates it with 100
    Then the apply fails and nothing is written

  @test:TestCreateAdoptsOnlyAnIdenticalPolicy
  Scenario: A new resource adopts only an identical policy
    Given a stored policy
    When the configuration adds or drops any field of it
    Then the apply fails naming that field
    # A field the configuration adds is a change too: a policy with no org
    # governs every org, and naming one narrows it.

  @test:TestUpdateRefusesAPolicyWrittenSinceThePlan
  Scenario: The policy was written between the plan and the apply
    Given a plan made before somebody else changed the policy
    When it is applied
    Then nothing is written and a new plan is asked for

  @test:TestUpdateRefusesAPolicyDeletedSinceThePlan
  Scenario: The policy was deleted between the plan and the apply
    Given a plan that updates a policy somebody has since deleted
    When it is applied
    Then nothing is written and a new plan is asked for

  @test:TestUpdateFromStateOfAnEarlierVersion
  Scenario: State from an earlier version, applied without a refresh
    Given a stored rule that the old state never held
    When the operator applies
    Then nothing is written and a refresh is asked for

  @test:TestReadCarriesEveryFieldIntoState
  Scenario: Every field Wardryx returns is read
    Given a stored policy with every field set
    When it is read back
    Then each one is in state

  @test:TestAnOrgLeftOutOfTheConfigurationKeepsTheStoredOne
  Scenario: An org the configuration does not name
    Given a policy whose org is stored in state
    When the configuration leaves org unset
    Then the plan keeps the stored org
    # This also keeps a change of org made outside Terraform, without a diff.
    # To have Terraform hold the org, set it, including org = "".

  @test:TestPolicyWritesTakeTurns
  Scenario: Many policies in one apply
    Given several policy writes at once
    Then one is in flight at a time
