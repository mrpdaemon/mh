package fakegh

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
)

// schemaText is the part of GitHub's schema that the fake answers, in GraphQL's own notation
// but without marks for lists and for values that are never null. A type that isn't here has
// no fields. Only a type with a __typename can be asked for with "... on".
const schemaText = `
Query {
  viewer: User
  repository(owner: String!, name: String!): Repository
  search(type: SearchType!, query: String!, first: Int, after: String, last: Int): SearchResultItemConnection
  node(id: ID!): Node
}
Repository {
  nameWithOwner: String visibility: RepositoryVisibility
  pullRequests(headRefName: String, orderBy: IssueOrder, first: Int, after: String, last: Int): PullRequestConnection
  pullRequest(number: Int!): PullRequest
  issueOrPullRequest(number: Int!): IssueOrPullRequest
}
Issue { __typename: String url: URI }
PullRequest {
  __typename: String number: Int url: URI title: String body: String state: PullRequestState isDraft: Boolean
  author: Actor viewerDidAuthor: Boolean repository: Repository
  mergeable: MergeableState isCrossRepository: Boolean
  baseRefName: String headRefName: String headRefOid: GitObjectID headRef: Ref
  reviewDecision: PullRequestReviewDecision statusCheckRollup: StatusCheckRollup
  viewerLatestReviewRequest: ReviewRequest
  reviewRequests(first: Int, after: String, last: Int): ReviewRequestConnection
  reviewThreads(first: Int, after: String, last: Int): PullRequestReviewThreadConnection
  reviews(first: Int, after: String, last: Int): PullRequestReviewConnection
  comments(first: Int, after: String, last: Int): IssueCommentConnection
  stack: PullRequestStack stackEntry: PullRequestStackEntry
  mergeCommit: CommitID mergedAt: DateTime
}
Actor { login: String }
User { __typename: String login: String isViewer: Boolean }
Ref { target: GitObject }
Commit { __typename: String committedDate: DateTime }
StatusCheckRollup { state: StatusState }
PullRequestStack { number: Int size: Int }
PullRequestStackEntry { position: Int }
ReviewRequest { id: ID requestedReviewer: RequestedReviewer }
PullRequestReviewThread {
  __typename: String id: ID path: String subjectType: PullRequestReviewThreadSubjectType
  line: Int startLine: Int originalLine: Int originalStartLine: Int diffSide: DiffSide startDiffSide: DiffSide
  isResolved: Boolean isOutdated: Boolean
  comments(first: Int, after: String, last: Int): PullRequestReviewCommentConnection
}
PullRequestReviewComment {
  __typename: String id: ID url: URI author: Actor viewerDidAuthor: Boolean body: String
  state: PullRequestReviewCommentState createdAt: DateTime publishedAt: DateTime
  originalCommit: CommitID pullRequestReview: ReviewID
}
PullRequestReview {
  id: ID url: URI author: Actor viewerDidAuthor: Boolean body: String
  state: PullRequestReviewState submittedAt: DateTime commit: CommitID comments: CommentCount
}
IssueComment { id: ID url: URI author: Actor viewerDidAuthor: Boolean body: String createdAt: DateTime }
PageInfo { hasNextPage: Boolean endCursor: String }
SearchResultItemConnection { totalCount: Int pageInfo: PageInfo nodes: SearchResultItem }
PullRequestConnection { totalCount: Int pageInfo: PageInfo nodes: PullRequest }
ReviewRequestConnection { totalCount: Int pageInfo: PageInfo nodes: ReviewRequest }
PullRequestReviewThreadConnection { totalCount: Int pageInfo: PageInfo nodes: PullRequestReviewThread }
PullRequestReviewCommentConnection { totalCount: Int pageInfo: PageInfo nodes: PullRequestReviewComment }
PullRequestReviewConnection { totalCount: Int pageInfo: PageInfo nodes: PullRequestReview }
IssueCommentConnection { totalCount: Int pageInfo: PageInfo nodes: IssueComment }

CommitID { oid: GitObjectID }
ReviewID { id: ID }
CommentCount { totalCount: Int }
`

// The last three types of schemaText are GitHub's Commit, PullRequestReview and
// PullRequestReviewCommentConnection, where the fake has only one field of them.

// members are the types of GitHub's unions and interfaces that the fake has.
var members = map[string][]string{
	"IssueOrPullRequest": {"Issue", "PullRequest"},
	"SearchResultItem":   {"Issue", "PullRequest"},
	"RequestedReviewer":  {"User"},
	"GitObject":          {"Commit"},
	"Node":               {"Issue", "PullRequest", "PullRequestReviewThread", "PullRequestReviewComment", "User", "Commit"},
}

type schemaField struct {
	of   string
	args map[string]string // their types
}

// schema has the fields of each type. It isn't read before it's needed, since every mh has it.
var schema = sync.OnceValue(func() map[string]map[string]schemaField {
	tokens, err := tokenize(schemaText)
	p := &parser{tokens: tokens, err: err}
	types := map[string]map[string]schemaField{}
	for len(p.tokens) > 0 {
		fields := map[string]schemaField{}
		types[p.next()] = fields
		p.expect("{")
		for p.until("}") {
			name, f := p.next(), schemaField{args: map[string]string{}}
			if p.skip("(") {
				for p.until(")") {
					arg := p.next()
					p.expect(":")
					f.args[arg] = p.next()
					if p.skip("!") {
						f.args[arg] += "!"
					}
				}
			}
			p.expect(":")
			f.of = p.next()
			fields[name] = f
		}
	}
	if p.err != nil {
		panic(p.err)
	}
	return types
})

// is says whether an object of a type matches "... on" another one.
func is(typename any, on string) bool {
	return typename == on || slices.ContainsFunc(members[on], func(m string) bool { return typename == m })
}

// check compares the query with the schema.
func (d *document) check() error {
	return d.checkFields("Query", d.fields, map[string]selection{}, nil)
}

// checkFields checks what's selected of a type. seen has the fields that the same object has
// been asked for already, by alias, and in the fragments around it.
func (d *document) checkFields(typ string, fields []selection, seen map[string]selection, in []string) error {
	for _, f := range fields {
		in := in
		if f.spread != "" {
			if slices.Contains(in, f.spread) {
				return fmt.Errorf("fragment %s spreads itself", f.spread)
			}
			in = append(slices.Clone(in), f.spread)
			if f = d.fragment(in[len(in)-1]); f.on == "" {
				return fmt.Errorf("it has no fragment %s", in[len(in)-1])
			}
		}
		if f.on != "" {
			known := schema()[f.on]["__typename"].of != "" || members[f.on] != nil
			if !known || !is(f.on, typ) && !is(typ, f.on) {
				return fmt.Errorf("a %s is never a %s that the fake knows", typ, f.on)
			}
			if err := d.checkFields(f.on, f.fields, seen, in); err != nil {
				return err
			}
			continue
		}
		field, ok := schema()[typ][f.name]
		if !ok && (f.name != "__typename" || members[typ] == nil) {
			return fmt.Errorf("the fake has no field %s of a %s", f.name, typ)
		}
		if err := field.checkArgs(f.args); err != nil {
			return fmt.Errorf("%s of a %s: %w", f.name, typ, err)
		}
		// GitHub merges what's asked for twice, which the fake can't do for an object.
		if other, ok := seen[f.alias]; ok && (other.name != f.name || f.fields != nil || !reflect.DeepEqual(other.args, f.args)) {
			return fmt.Errorf("it asks for two different %s of a %s", f.alias, typ)
		}
		seen[f.alias] = f
		if isObject := schema()[field.of] != nil || members[field.of] != nil; isObject != (f.fields != nil) {
			return fmt.Errorf("%s of a %s is a %s, and it selects %d of its fields", f.name, typ, field.of, len(f.fields))
		}
		if f.fields != nil {
			if err := d.checkFields(field.of, f.fields, map[string]selection{}, in); err != nil {
				return err
			}
		}
	}
	return nil
}

func (f schemaField) checkArgs(args map[string]argument) error {
	for name, arg := range args {
		want := strings.TrimSuffix(f.args[name], "!")
		isScalar := want == "String" || want == "Int" || want == "ID"
		if want == "" || isScalar && arg.kind != want || !isScalar && arg.kind != "" {
			return fmt.Errorf("argument %s is a %q, and not %v of type %q", name, want, arg.value, arg.kind)
		}
	}
	for name, kind := range f.args {
		if _, ok := args[name]; !ok && strings.HasSuffix(kind, "!") {
			return fmt.Errorf("argument %s is missing", name)
		}
	}
	if !strings.HasSuffix(f.of, "Connection") {
		return nil
	}
	_, forward := args["first"]
	_, backward := args["last"]
	_, after := args["after"]
	size, _ := args["first"].value.(int)
	if backward {
		size, _ = args["last"].value.(int)
	}
	if forward == backward || backward && after || size < 1 || size > 100 {
		return fmt.Errorf("it takes first, which can have an after, or last, each from 1 to 100, and not %v", args)
	}
	return nil
}
