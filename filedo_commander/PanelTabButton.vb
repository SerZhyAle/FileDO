Imports System.Windows.Automation.Peers
Imports System.Windows.Automation.Provider

' FILEDO-0932: a folder tab is a button to WPF, a tab to UI Automation - it says which one is selected.
Friend NotInheritable Class PanelTabButton
    Inherits Button

    Friend ReadOnly Property IsActiveTab As Boolean

    Friend Sub New(active As Boolean)
        IsActiveTab = active
        ' Implicit styles are keyed by the exact type: take the one of a plain button.
        SetResourceReference(StyleProperty, GetType(Button))
    End Sub

    Friend Sub Activate()
        OnClick()
    End Sub

    Protected Overrides Function OnCreateAutomationPeer() As AutomationPeer
        Return New PanelTabButtonAutomationPeer(Me)
    End Function
End Class

Friend NotInheritable Class PanelTabButtonAutomationPeer
    Inherits ButtonAutomationPeer
    Implements ISelectionItemProvider

    Private ReadOnly _tab As PanelTabButton

    Friend Sub New(owner As PanelTabButton)
        MyBase.New(owner)
        _tab = owner
    End Sub

    Protected Overrides Function GetAutomationControlTypeCore() As AutomationControlType
        Return AutomationControlType.TabItem
    End Function

    Public Overrides Function GetPattern(patternInterface As PatternInterface) As Object
        If patternInterface = PatternInterface.SelectionItem Then Return Me
        Return MyBase.GetPattern(patternInterface)
    End Function

    Public ReadOnly Property IsSelected As Boolean Implements ISelectionItemProvider.IsSelected
        Get
            Return _tab.IsActiveTab
        End Get
    End Property

    Public ReadOnly Property SelectionContainer As IRawElementProviderSimple Implements ISelectionItemProvider.SelectionContainer
        Get
            Return Nothing
        End Get
    End Property

    Public Sub [Select]() Implements ISelectionItemProvider.Select
        _tab.Activate()
    End Sub

    Public Sub AddToSelection() Implements ISelectionItemProvider.AddToSelection
        If Not _tab.IsActiveTab Then Throw New InvalidOperationException()
    End Sub

    ' One tab is always selected.
    Public Sub RemoveFromSelection() Implements ISelectionItemProvider.RemoveFromSelection
        If _tab.IsActiveTab Then Throw New InvalidOperationException()
    End Sub
End Class
